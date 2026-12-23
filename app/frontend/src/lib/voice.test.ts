import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  VOICE_SAMPLE_RATE,
  VoiceAudioCapture,
  bytesToBase64,
  computeRMSLevel,
  createPTTController,
  downsampleFloat32,
  encodeWAV16kMono,
  shouldTriggerSpacePTT,
  type PTTTranscribeRequest,
  type PTTTranscribeResponse,
  type SpacePTTContext,
  type VoiceAudioCaptureLike,
} from './voice';

function makeMockCapture(opts: {
  snapshot?: string | null;
  finalWav?: string | null;
  level?: number;
  durationMs?: number;
  startError?: Error;
} = {}): VoiceAudioCaptureLike & {
  started: boolean;
  stopped: boolean;
  cancelled: boolean;
  snapshotCalls: number;
} {
  return {
    started: false,
    stopped: false,
    cancelled: false,
    snapshotCalls: 0,
    async start() {
      if (opts.startError) {
        throw opts.startError;
      }
      this.started = true;
    },
    getSnapshotWAVBase64() {
      this.snapshotCalls++;
      return opts.snapshot === undefined ? 'UklGRg==' : opts.snapshot;
    },
    getLevel() {
      return opts.level ?? 0.42;
    },
    getDurationMs() {
      return opts.durationMs ?? 800;
    },
    async stopAndGetWAVBase64() {
      this.stopped = true;
      return opts.finalWav === undefined ? 'UklGRmZpbmFs' : opts.finalWav;
    },
    cancel() {
      this.cancelled = true;
    },
  };
}

describe('audio DSP and WAV encoding', () => {
  it('downsamples 48 kHz mono Float32 to 16 kHz with averaging', () => {
    const input = new Float32Array(480);
    for (let i = 0; i < input.length; i++) {
      input[i] = Math.sin((2 * Math.PI * 440 * i) / 48000);
    }
    const out = downsampleFloat32(input, 48000, VOICE_SAMPLE_RATE);
    expect(out.length).toBe(160);

    // Constant signal preserves exact amplitude across resampling.
    const dc = new Float32Array(300).fill(0.5);
    const dcOut = downsampleFloat32(dc, 48000, 16000);
    expect(dcOut.length).toBe(100);
    expect(dcOut[0]).toBeCloseTo(0.5, 5);
    expect(dcOut[99]).toBeCloseTo(0.5, 5);

    // Empty and same-rate inputs return cleanly.
    expect(downsampleFloat32(new Float32Array(0), 48000, 16000).length).toBe(0);
    const same = downsampleFloat32(new Float32Array([0.1, -0.2]), 16000, 16000);
    expect(Array.from(same)).toEqual([
      expect.closeTo(0.1, 5),
      expect.closeTo(-0.2, 5),
    ]);
  });

  it('encodes valid 44-byte RIFF PCM16 16 kHz mono WAV and base64', () => {
    const samples = new Float32Array([0, 1, -1, 0.5, -0.5, 2.0, -2.0, Number.NaN]);
    const wav = encodeWAV16kMono(samples);
    expect(wav.length).toBe(44 + samples.length * 2);

    const view = new DataView(wav.buffer, wav.byteOffset, wav.byteLength);
    const str = (start: number, len: number) =>
      String.fromCharCode(...wav.subarray(start, start + len));

    expect(str(0, 4)).toBe('RIFF');
    expect(view.getUint32(4, true)).toBe(36 + samples.length * 2);
    expect(str(8, 4)).toBe('WAVE');
    expect(str(12, 4)).toBe('fmt ');
    expect(view.getUint32(16, true)).toBe(16);
    expect(view.getUint16(20, true)).toBe(1); // PCM
    expect(view.getUint16(22, true)).toBe(1); // mono
    expect(view.getUint32(24, true)).toBe(16000);
    expect(view.getUint32(28, true)).toBe(32000);
    expect(view.getUint16(32, true)).toBe(2);
    expect(view.getUint16(34, true)).toBe(16);
    expect(str(36, 4)).toBe('data');
    expect(view.getUint32(40, true)).toBe(samples.length * 2);

    // Verify clamped PCM16 values.
    expect(view.getInt16(44, true)).toBe(0);
    expect(view.getInt16(46, true)).toBe(32767);
    expect(view.getInt16(48, true)).toBe(-32768);
    expect(view.getInt16(54, true)).toBe(32767); // clamped +2.0
    expect(view.getInt16(56, true)).toBe(-32768); // clamped -2.0
    expect(view.getInt16(58, true)).toBe(0); // NaN -> 0

    const b64 = bytesToBase64(wav);
    expect(Buffer.from(b64, 'base64')).toEqual(Buffer.from(wav));
  });

  it('computes normalized RMS levels in [0, 1]', () => {
    expect(computeRMSLevel(new Float32Array(0))).toBe(0);
    expect(computeRMSLevel(new Float32Array([0, 0, 0, 0]))).toBe(0);
    expect(computeRMSLevel(new Float32Array([0.5, -0.5, 0.5, -0.5]))).toBeCloseTo(0.5, 5);
    expect(computeRMSLevel(new Float32Array([1, -1, 1, -1]))).toBe(1);
    expect(computeRMSLevel(new Float32Array([3, -3]))).toBe(1); // clamped
  });
});

describe('VoiceAudioCapture', () => {
  it('captures PCM via ScriptProcessor fallback, filters silence, and stops mic tracks cleanly', async () => {
    const trackStop = vi.fn();
    const fakeStream = {
      getTracks: () => [{ stop: trackStop }],
    } as unknown as MediaStream;

    let audioCb: ((ev: AudioProcessingEvent) => void) | null = null;
    const disconnectSpies = {
      source: vi.fn(),
      processor: vi.fn(),
      gain: vi.fn(),
    };
    const closeSpy = vi.fn().mockResolvedValue(undefined);

    const fakeCtx = {
      sampleRate: 48000,
      state: 'running',
      destination: {},
      createMediaStreamSource: () => ({ connect: vi.fn(), disconnect: disconnectSpies.source }),
      createGain: () => ({ gain: { value: 1 }, connect: vi.fn(), disconnect: disconnectSpies.gain }),
      createScriptProcessor: () => ({
        connect: vi.fn(),
        disconnect: disconnectSpies.processor,
        set onaudioprocess(fn: ((ev: AudioProcessingEvent) => void) | null) {
          audioCb = fn;
        },
      }),
      close: closeSpy,
    } as unknown as AudioContext;

    const capture = new VoiceAudioCapture({
      getUserMedia: vi.fn().mockResolvedValue(fakeStream),
      createAudioContext: () => fakeCtx,
    });

    await capture.start();
    expect(audioCb).not.toBeNull();

    // Feed 300ms of silence -> snapshot should be null.
    const silence = new Float32Array(14400);
    audioCb!({ inputBuffer: { getChannelData: () => silence } } as unknown as AudioProcessingEvent);
    expect(capture.getSnapshotWAVBase64()).toBeNull();
    expect(capture.getLevel()).toBe(0);

    // Feed 300ms of speech-like tone -> snapshot returns valid RIFF WAV base64.
    const tone = new Float32Array(14400);
    for (let i = 0; i < tone.length; i++) {
      tone[i] = 0.25 * Math.sin((2 * Math.PI * 300 * i) / 48000);
    }
    audioCb!({ inputBuffer: { getChannelData: () => tone } } as unknown as AudioProcessingEvent);
    expect(capture.getLevel()).toBeGreaterThan(0.1);
    expect(capture.getDurationMs()).toBeGreaterThanOrEqual(500);

    const snap = capture.getSnapshotWAVBase64();
    expect(snap).not.toBeNull();
    const raw = Buffer.from(snap!, 'base64');
    expect(raw.subarray(0, 4).toString('ascii')).toBe('RIFF');
    expect(raw.subarray(8, 12).toString('ascii')).toBe('WAVE');

    const finalB64 = await capture.stopAndGetWAVBase64();
    expect(finalB64).toBe(snap);
    expect(trackStop).toHaveBeenCalledTimes(1);
    expect(disconnectSpies.source).toHaveBeenCalledTimes(1);
    expect(disconnectSpies.processor).toHaveBeenCalledTimes(1);
    expect(disconnectSpies.gain).toHaveBeenCalledTimes(1);
    expect(closeSpy).toHaveBeenCalledTimes(1);
  });

  it('releases mic tracks if cancelled while getUserMedia is pending', async () => {
    const trackStop = vi.fn();
    let resolveMedia!: (s: MediaStream) => void;
    const mediaPromise = new Promise<MediaStream>((resolve) => {
      resolveMedia = resolve;
    });

    const capture = new VoiceAudioCapture({
      getUserMedia: () => mediaPromise,
    });

    const startPromise = capture.start();
    capture.cancel();
    resolveMedia({ getTracks: () => [{ stop: trackStop }] } as unknown as MediaStream);
    await startPromise;

    expect(trackStop).toHaveBeenCalledTimes(1);
  });
});

describe('shouldTriggerSpacePTT', () => {
  const spaceEvent = { key: ' ', code: 'Space' };

  it('triggers on non-editable targets when voice is enabled', () => {
    const ctx: SpacePTTContext = { voiceEnabled: true, isTargetEditable: false };
    expect(shouldTriggerSpacePTT(spaceEvent, ctx)).toBe(true);
  });

  it('triggers in the active composer textarea whether empty or non-empty, and on Ctrl+Shift+Space', () => {
    const composer = { tagName: 'TEXTAREA', value: '' } as unknown as HTMLElement;
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer },
      ),
    ).toBe(true);

    // Whitespace-only composer triggers PTT.
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: '   ' },
      ),
    ).toBe(true);

    // Non-empty active composer also allows hold-Spacebar PTT so dictation can re-engage after typing.
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: 'hello' },
      ),
    ).toBe(true);

    // Ctrl+Shift+Space triggers instant PTT even inside non-empty composer or other inputs.
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, ctrlKey: true, shiftKey: true, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: 'hello' },
      ),
    ).toBe(true);
  });

  it('ignores other inputs, modifiers, repeats, IME composition, modals, palettes, and disabled voice', () => {
    const otherInput = { tagName: 'INPUT', value: '' } as unknown as HTMLElement;
    const otherTextarea = { tagName: 'TEXTAREA', value: '' } as unknown as HTMLElement;
    const selectEl = { tagName: 'SELECT' } as unknown as HTMLElement;
    const editableDiv = { tagName: 'DIV', isContentEditable: true } as unknown as HTMLElement;

    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: otherInput }, { voiceEnabled: true })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: otherTextarea }, { voiceEnabled: true })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: selectEl }, { voiceEnabled: true })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: editableDiv }, { voiceEnabled: true })).toBe(false);

    const okCtx: SpacePTTContext = { voiceEnabled: true, isTargetEditable: false };
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, altKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, repeat: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, isComposing: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ key: 'a', code: 'KeyA' }, okCtx)).toBe(false);

    expect(shouldTriggerSpacePTT(spaceEvent, { voiceEnabled: false, isTargetEditable: false })).toBe(false);
    expect(shouldTriggerSpacePTT(spaceEvent, { voiceEnabled: true, modalOpen: true, isTargetEditable: false })).toBe(false);
    expect(shouldTriggerSpacePTT(spaceEvent, { voiceEnabled: true, paletteOpen: true, isTargetEditable: false })).toBe(false);
  });
});

describe('createPTTController', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('treats quick Spacebar tap (< holdDelayMs) as a normal tap without recording', async () => {
    const cap = makeMockCapture();
    const transcribe = vi.fn<(_: PTTTranscribeRequest) => Promise<PTTTranscribeResponse>>();
    const onClearEmptySpace = vi.fn();

    const ctrl = createPTTController({
      getHoldDelayMs: () => 300,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: '' }),
      createCapture: () => cap,
      transcribe,
      onClearEmptySpace,
    });

    ctrl.handleKeyDown({ key: ' ', code: 'Space' });
    expect(ctrl.getState().state).toBe('holding');

    await vi.advanceTimersByTimeAsync(150);
    ctrl.handleKeyUp({ key: ' ', code: 'Space' });

    expect(ctrl.getState().state).toBe('idle');
    expect(cap.started).toBe(false);
    expect(onClearEmptySpace).not.toHaveBeenCalled();
    expect(transcribe).not.toHaveBeenCalled();
  });

  it('aborts Spacebar hold immediately on fast-typist key rollover and supports non-empty re-engage + Ctrl+Shift+Space', async () => {
    const cap = makeMockCapture();
    const transcribe = vi.fn<(_: PTTTranscribeRequest) => Promise<PTTTranscribeResponse>>(
      async () => ({ text: 'appended dictation' }),
    );
    const onClearTriggerSpace = vi.fn();
    const onFinalTranscript = vi.fn();

    const ctrl = createPTTController({
      getHoldDelayMs: () => 300,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: 'already typed ' }),
      createCapture: () => cap,
      transcribe,
      onClearTriggerSpace,
      onFinalTranscript,
    });

    // 1. Key rollover: press Space then press 'a' 50ms later -> hold aborts cleanly, no recording.
    ctrl.handleKeyDown({ key: ' ', code: 'Space' });
    expect(ctrl.getState().state).toBe('holding');
    await vi.advanceTimersByTimeAsync(50);
    expect(ctrl.handleKeyDown({ key: 'a', code: 'KeyA' })).toBe(false);
    expect(ctrl.getState().state).toBe('idle');
    await vi.advanceTimersByTimeAsync(400);
    expect(cap.started).toBe(false);
    expect(onClearTriggerSpace).not.toHaveBeenCalled();

    // 2. Deliberate Spacebar hold in non-empty composer -> strips single trigger space and records.
    ctrl.handleKeyDown({ key: ' ', code: 'Space' });
    expect(ctrl.getState().state).toBe('holding');
    await vi.advanceTimersByTimeAsync(300);
    expect(ctrl.getState().state).toBe('recording');
    expect(onClearTriggerSpace).toHaveBeenCalledTimes(1);

    ctrl.handleKeyUp({ key: ' ', code: 'Space' });
    await vi.runAllTimersAsync();
    await Promise.resolve();
    expect(onFinalTranscript).toHaveBeenCalledWith('appended dictation');
    expect(ctrl.getState().state).toBe('idle');

    // 3. Ctrl+Shift+Space starts recording immediately with 0ms hold delay and prevents default.
    const cap2 = makeMockCapture();
    const instantCtrl = createPTTController({
      getHoldDelayMs: () => 500,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: 'existing' }),
      createCapture: () => cap2,
      transcribe,
      onClearTriggerSpace,
    });
    const prevent = vi.fn();
    expect(
      instantCtrl.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, shiftKey: true, preventDefault: prevent }),
    ).toBe(true);
    expect(prevent).toHaveBeenCalledTimes(1);
    expect(instantCtrl.getState().state).toBe('recording');
    await Promise.resolve();
    expect(cap2.started).toBe(true);
    instantCtrl.cancel();
  });

  it('transitions holding -> recording -> live preview (single-flight) -> transcribing -> idle', async () => {
    const cap = makeMockCapture({ snapshot: 'cHJldmlldw==', finalWav: 'ZmluYWw=' });
    let resolvePreview1!: (v: PTTTranscribeResponse) => void;
    const preview1Promise = new Promise<PTTTranscribeResponse>((r) => {
      resolvePreview1 = r;
    });

    const requests: PTTTranscribeRequest[] = [];
    const transcribe = vi.fn((req: PTTTranscribeRequest) => {
      requests.push(req);
      if (req.isPreview && requests.length === 1) {
        return preview1Promise;
      }
      return Promise.resolve({ text: req.isPreview ? 'second preview' : 'final command text' });
    });

    const onClearEmptySpace = vi.fn();
    const onPreviewText = vi.fn();
    const onFinalTranscript = vi.fn();
    const states: string[] = [];

    const ctrl = createPTTController({
      getHoldDelayMs: () => 300,
      previewIntervalMs: 1200,
      levelPollIntervalMs: 100,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: '' }),
      createCapture: () => cap,
      transcribe,
      onClearEmptySpace,
      onPreviewText,
      onFinalTranscript,
      onStateChange: (s) => {
        if (states[states.length - 1] !== s.state) {
          states.push(s.state);
        }
      },
    });

    const preventDefault = vi.fn();
    ctrl.handleKeyDown({ key: ' ', code: 'Space', preventDefault });
    expect(ctrl.getState().state).toBe('holding');
    // Empty composer keydown allows quick tap (does not preventDefault on initial press).
    expect(preventDefault).not.toHaveBeenCalled();

    // Repeat while holding IS prevented.
    const repeatPrevent = vi.fn();
    ctrl.handleKeyDown({ key: ' ', code: 'Space', repeat: true, preventDefault: repeatPrevent });
    expect(repeatPrevent).toHaveBeenCalledTimes(1);

    // Hold reaches 300ms -> starts recording and clears empty composer space.
    await vi.advanceTimersByTimeAsync(300);
    expect(ctrl.getState().state).toBe('recording');
    expect(cap.started).toBe(true);
    expect(onClearEmptySpace).toHaveBeenCalledTimes(1);

    // First preview fires at 1200ms.
    await vi.advanceTimersByTimeAsync(1200);
    expect(requests.length).toBe(1);
    expect(requests[0]).toEqual({ audioBase64: 'cHJldmlldw==', isPreview: true });

    // While first preview is still in flight, next tick at +1200ms is skipped (single-flight).
    await vi.advanceTimersByTimeAsync(1200);
    expect(requests.length).toBe(1);

    // First preview completes -> updates previewText.
    resolvePreview1({ text: 'live preview words' });
    await Promise.resolve();
    await Promise.resolve();
    expect(onPreviewText).toHaveBeenCalledWith('live preview words');
    expect(ctrl.getState().previewText).toBe('live preview words');

    // Spacebar released -> transitions to transcribing -> delivers final transcript -> idle.
    const upPrevent = vi.fn();
    ctrl.handleKeyUp({ key: ' ', code: 'Space', preventDefault: upPrevent });
    expect(upPrevent).toHaveBeenCalledTimes(1);
    await vi.runAllTimersAsync();
    await Promise.resolve();

    expect(cap.stopped).toBe(true);
    expect(onFinalTranscript).toHaveBeenCalledWith('final command text');
    expect(ctrl.getState().state).toBe('idle');
    expect(states).toEqual(['holding', 'recording', 'transcribing', 'idle']);
  });

  it('cancels recording or transcribing on Escape and releases microphone cleanly', async () => {
    const cap = makeMockCapture();
    let resolveFinal!: (v: PTTTranscribeResponse) => void;
    const transcribe = vi.fn(
      () =>
        new Promise<PTTTranscribeResponse>((resolve) => {
          resolveFinal = resolve;
        }),
    );
    const onFinalTranscript = vi.fn();

    const ctrl = createPTTController({
      getHoldDelayMs: () => 200,
      getContext: () => ({ voiceEnabled: true, isTargetEditable: false }),
      createCapture: () => cap,
      transcribe,
      onFinalTranscript,
    });

    ctrl.handleKeyDown({ key: ' ', code: 'Space' });
    await vi.advanceTimersByTimeAsync(200);
    expect(ctrl.getState().state).toBe('recording');

    // Escape during recording cancels and calls capture.cancel().
    const escPrevent = vi.fn();
    expect(ctrl.handleKeyDown({ key: 'Escape', preventDefault: escPrevent })).toBe(true);
    expect(escPrevent).toHaveBeenCalledTimes(1);
    expect(cap.cancelled).toBe(true);
    expect(ctrl.getState().state).toBe('idle');

    // Start manual recording, enter transcribing, then Escape discards late final transcript.
    const cap2 = makeMockCapture();
    const ctrl2 = createPTTController({
      getContext: () => ({ voiceEnabled: true, isTargetEditable: false }),
      createCapture: () => cap2,
      transcribe,
      onFinalTranscript,
    });
    await ctrl2.startManualRecording();
    expect(ctrl2.getState().state).toBe('recording');

    const stopPromise = ctrl2.stopAndTranscribe();
    await Promise.resolve();
    expect(ctrl2.getState().state).toBe('transcribing');

    ctrl2.handleKeyDown({ key: 'Escape' });
    expect(ctrl2.getState().state).toBe('idle');

    resolveFinal({ text: 'stale cancelled transcript' });
    await stopPromise;
    expect(onFinalTranscript).not.toHaveBeenCalled();
  });
});
