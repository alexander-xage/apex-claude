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

  it('NEVER triggers on plain Spacebar anywhere (composer, other inputs, or non-editable areas)', () => {
    const composer = { tagName: 'TEXTAREA', value: '' } as unknown as HTMLElement;
    const otherInput = { tagName: 'INPUT', value: '' } as unknown as HTMLElement;
    const selectEl = { tagName: 'SELECT' } as unknown as HTMLElement;
    const editableDiv = { tagName: 'DIV', isContentEditable: true } as unknown as HTMLElement;

    expect(shouldTriggerSpacePTT(spaceEvent, { voiceEnabled: true, isTargetEditable: false })).toBe(false);
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: '' },
      ),
    ).toBe(false);
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: '   ' },
      ),
    ).toBe(false);
    expect(
      shouldTriggerSpacePTT(
        { ...spaceEvent, target: composer },
        { voiceEnabled: true, composerElement: composer, composerValue: 'hello' },
      ),
    ).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: otherInput }, { voiceEnabled: true })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: selectEl }, { voiceEnabled: true })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, target: editableDiv }, { voiceEnabled: true })).toBe(false);
    expect(
      shouldTriggerSpacePTT({ ...spaceEvent, shiftKey: true }, { voiceEnabled: true, isTargetEditable: false }),
    ).toBe(false);
  });

  it('triggers on Ctrl+Space and Ctrl+Shift+Space, and ignores Cmd+Space (macOS Spotlight)', () => {
    const composer = { tagName: 'TEXTAREA', value: 'hello' } as unknown as HTMLElement;
    const composerCtx: SpacePTTContext = { voiceEnabled: true, composerElement: composer, composerValue: 'hello' };
    const nonEditableCtx: SpacePTTContext = { voiceEnabled: true, isTargetEditable: false };

    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true, target: composer }, composerCtx)).toBe(true);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true, shiftKey: true, target: composer }, composerCtx)).toBe(true);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true }, nonEditableCtx)).toBe(true);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true, target: composer }, composerCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true, shiftKey: true, target: composer }, composerCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true }, nonEditableCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true, metaKey: true }, nonEditableCtx)).toBe(false);
  });

  it('ignores Alt combinations, repeats, IME composition, modals, palettes, non-Space keys, and disabled voice', () => {
    const okCtx: SpacePTTContext = { voiceEnabled: true, isTargetEditable: false };
    expect(shouldTriggerSpacePTT({ ...spaceEvent, altKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true, altKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true, altKey: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true, repeat: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true, isComposing: true }, okCtx)).toBe(false);
    expect(shouldTriggerSpacePTT({ key: 'a', code: 'KeyA', metaKey: true }, okCtx)).toBe(false);

    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true }, { voiceEnabled: false, isTargetEditable: false })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, metaKey: true }, { voiceEnabled: true, modalOpen: true, isTargetEditable: false })).toBe(false);
    expect(shouldTriggerSpacePTT({ ...spaceEvent, ctrlKey: true }, { voiceEnabled: true, paletteOpen: true, isTargetEditable: false })).toBe(false);
  });
});

describe('createPTTController', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('NEVER triggers recording when pressing or holding plain Spacebar (in composer or outside)', async () => {
    const cap = makeMockCapture();
    const transcribe = vi.fn<(_: PTTTranscribeRequest) => Promise<PTTTranscribeResponse>>();

    for (const ctx of [
      { voiceEnabled: true, isTargetComposer: true, composerValue: '' },
      { voiceEnabled: true, isTargetComposer: true, composerValue: 'typing words ' },
      { voiceEnabled: true, isTargetEditable: false },
    ]) {
      const ctrl = createPTTController({
        getHoldDelayMs: () => 200,
        getContext: () => ctx,
        createCapture: () => cap,
        transcribe,
      });

      const prevent = vi.fn();
      expect(ctrl.handleKeyDown({ key: ' ', code: 'Space', preventDefault: prevent })).toBe(false);
      expect(prevent).not.toHaveBeenCalled();
      expect(ctrl.getState().state).toBe('idle');

      // Holding Spacebar with key-repeat events for 1000ms still never triggers recording.
      await vi.advanceTimersByTimeAsync(500);
      expect(ctrl.handleKeyDown({ key: ' ', code: 'Space', repeat: true, preventDefault: prevent })).toBe(false);
      await vi.advanceTimersByTimeAsync(500);
      expect(ctrl.getState().state).toBe('idle');
      expect(cap.started).toBe(false);
      expect(transcribe).not.toHaveBeenCalled();

      ctrl.handleKeyUp({ key: ' ', code: 'Space' });
      expect(ctrl.getState().state).toBe('idle');
    }
  });

  it('starts recording immediately on Ctrl+Space with preventDefault and stops on releasing Space or Control', async () => {
    const cap1 = makeMockCapture();
    const transcribe = vi.fn<(_: PTTTranscribeRequest) => Promise<PTTTranscribeResponse>>(
      async () => ({ text: 'dictated text' }),
    );
    const onFinalTranscript = vi.fn();

    const ctrl = createPTTController({
      getHoldDelayMs: () => 500,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: 'existing' }),
      createCapture: () => cap1,
      transcribe,
      onFinalTranscript,
    });

    // Cmd+Space is ignored (reserved for macOS Spotlight).
    expect(ctrl.handleKeyDown({ key: ' ', code: 'Space', metaKey: true })).toBe(false);
    expect(ctrl.getState().state).toBe('idle');

    // 1. Ctrl+Space starts immediately, prevents default, and stops on releasing Space.
    const prevent1 = vi.fn();
    expect(
      ctrl.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, preventDefault: prevent1 }),
    ).toBe(true);
    expect(prevent1).toHaveBeenCalledTimes(1);
    expect(ctrl.getState().state).toBe('recording');
    await Promise.resolve();
    expect(cap1.started).toBe(true);

    // Repeat Space while holding Ctrl+Space is swallowed.
    const repeatPrevent = vi.fn();
    expect(
      ctrl.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, repeat: true, preventDefault: repeatPrevent }),
    ).toBe(true);
    expect(repeatPrevent).toHaveBeenCalledTimes(1);

    // Releasing Space stops and transcribes cleanly.
    const spaceUpPrevent = vi.fn();
    expect(ctrl.handleKeyUp({ key: ' ', code: 'Space', preventDefault: spaceUpPrevent })).toBe(true);
    expect(spaceUpPrevent).toHaveBeenCalledTimes(1);
    await vi.runAllTimersAsync();
    await Promise.resolve();
    expect(cap1.stopped).toBe(true);
    expect(onFinalTranscript).toHaveBeenCalledWith('dictated text');
    expect(ctrl.getState().state).toBe('idle');

    // 2. Ctrl+Space starts immediately and stops on releasing Control.
    const cap2 = makeMockCapture();
    const ctrl2 = createPTTController({
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: '' }),
      createCapture: () => cap2,
      transcribe,
      onFinalTranscript,
    });
    const prevent2 = vi.fn();
    expect(
      ctrl2.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, preventDefault: prevent2 }),
    ).toBe(true);
    expect(prevent2).toHaveBeenCalledTimes(1);
    expect(ctrl2.getState().state).toBe('recording');
    await Promise.resolve();
    expect(cap2.started).toBe(true);

    expect(ctrl2.handleKeyUp({ key: 'Control', code: 'ControlLeft' })).toBe(true);
    await vi.runAllTimersAsync();
    await Promise.resolve();
    expect(cap2.stopped).toBe(true);
    expect(ctrl2.getState().state).toBe('idle');

    // 3. Ctrl+Shift+Space also continues working cleanly.
    const cap3 = makeMockCapture();
    const ctrl3 = createPTTController({
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: 'existing' }),
      createCapture: () => cap3,
      transcribe,
    });
    const prevent3 = vi.fn();
    expect(
      ctrl3.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, shiftKey: true, preventDefault: prevent3 }),
    ).toBe(true);
    expect(prevent3).toHaveBeenCalledTimes(1);
    expect(ctrl3.getState().state).toBe('recording');
    ctrl3.cancel();
  });

  it('transitions recording -> live preview (single-flight) -> transcribing -> idle on Ctrl+Space', async () => {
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

    const onPreviewText = vi.fn();
    const onFinalTranscript = vi.fn();
    const states: string[] = [];

    const ctrl = createPTTController({
      previewIntervalMs: 1200,
      levelPollIntervalMs: 100,
      getContext: () => ({ voiceEnabled: true, isTargetComposer: true, composerValue: '' }),
      createCapture: () => cap,
      transcribe,
      onPreviewText,
      onFinalTranscript,
      onStateChange: (s) => {
        if (states[states.length - 1] !== s.state) {
          states.push(s.state);
        }
      },
    });

    const preventDefault = vi.fn();
    expect(ctrl.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true, preventDefault })).toBe(true);
    expect(preventDefault).toHaveBeenCalledTimes(1);
    expect(ctrl.getState().state).toBe('recording');
    await Promise.resolve();
    expect(cap.started).toBe(true);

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
    expect(ctrl.handleKeyUp({ key: ' ', code: 'Space', preventDefault: upPrevent })).toBe(true);
    expect(upPrevent).toHaveBeenCalledTimes(1);
    await vi.runAllTimersAsync();
    await Promise.resolve();

    expect(cap.stopped).toBe(true);
    expect(onFinalTranscript).toHaveBeenCalledWith('final command text');
    expect(ctrl.getState().state).toBe('idle');
    expect(states).toEqual(['recording', 'transcribing', 'idle']);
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
      getContext: () => ({ voiceEnabled: true, isTargetEditable: false }),
      createCapture: () => cap,
      transcribe,
      onFinalTranscript,
    });

    ctrl.handleKeyDown({ key: ' ', code: 'Space', ctrlKey: true });
    await Promise.resolve();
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
