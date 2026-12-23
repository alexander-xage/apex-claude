/**
 * Pure TypeScript Web Audio capture, 16 kHz PCM16 WAV encoding, hold-Spacebar
 * Push-to-Talk policy, and single-flight live-preview controller for ApexCode's
 * 100% local open-source whisper.cpp Voice Mode.
 *
 * Strictly uses Web Audio + local backend transcription — zero cloud APIs and
 * zero browser Web Speech APIs.
 */

export const VOICE_SAMPLE_RATE = 16000;
export const DEFAULT_HOLD_DELAY_MS = 300;
export const DEFAULT_PREVIEW_INTERVAL_MS = 1200;
export const DEFAULT_LEVEL_POLL_INTERVAL_MS = 60;
export const DEFAULT_SILENCE_RMS_THRESHOLD = 0.004;
export const DEFAULT_MIN_AUDIO_MS = 180;
export const DEFAULT_MAX_AUDIO_MS = 5 * 60 * 1000; // 5 minutes (~9.6 MB WAV)

export type PTTState = 'idle' | 'holding' | 'recording' | 'transcribing';

export interface PTTStateSnapshot {
  state: PTTState;
  level: number;
  durationMs: number;
  previewText: string;
  error: string | null;
}

export interface SpacePTTKeyEvent {
  key: string;
  code?: string;
  ctrlKey?: boolean;
  altKey?: boolean;
  metaKey?: boolean;
  shiftKey?: boolean;
  repeat?: boolean;
  isComposing?: boolean;
  target?: EventTarget | null;
  preventDefault?: () => void;
}

export interface SpacePTTContext {
  voiceEnabled: boolean;
  modalOpen?: boolean;
  paletteOpen?: boolean;
  /** Active chat composer textarea element, if present in the DOM. */
  composerElement?: HTMLElement | null;
  /** Optional explicit composer text value (falls back to textarea.value). */
  composerValue?: string;
  /** Optional explicit override for headless tests without DOM elements. */
  isTargetEditable?: boolean;
  /** Optional explicit override indicating event.target is the active composer. */
  isTargetComposer?: boolean;
}

export interface VoiceAudioCaptureLike {
  start(): Promise<void>;
  getSnapshotWAVBase64(): string | null;
  getLevel(): number;
  getDurationMs(): number;
  stopAndGetWAVBase64(): Promise<string | null>;
  cancel(): void;
}

export interface PTTTranscribeRequest {
  audioBase64: string;
  isPreview: boolean;
}

export interface PTTTranscribeResponse {
  text: string;
}

export interface PTTControllerOptions {
  getHoldDelayMs?: () => number;
  isLivePreviewEnabled?: () => boolean;
  previewIntervalMs?: number;
  levelPollIntervalMs?: number;
  getContext: () => SpacePTTContext;
  createCapture?: () => VoiceAudioCaptureLike;
  transcribe: (req: PTTTranscribeRequest) => Promise<PTTTranscribeResponse>;
  onStateChange?: (snapshot: PTTStateSnapshot) => void;
  onPreviewText?: (text: string) => void;
  onFinalTranscript?: (text: string) => void;
  onClearEmptySpace?: () => void;
  /** Called when Spacebar hold in the composer transitions to recording to strip the single trigger space. */
  onClearTriggerSpace?: () => void;
  onError?: (error: string) => void;
}

export interface PTTController {
  getState(): PTTStateSnapshot;
  handleKeyDown(event: SpacePTTKeyEvent): boolean;
  handleKeyUp(event: SpacePTTKeyEvent): boolean;
  startManualRecording(): Promise<void>;
  stopAndTranscribe(): Promise<void>;
  cancel(): void;
  destroy(): void;
}

/**
 * Downsamples (or resamples) mono Float32 PCM audio from `inRate` to `outRate` (default 16 kHz).
 * Uses box-filter averaging when downsampling to attenuate aliasing before Whisper inference.
 */
export function downsampleFloat32(
  samples: Float32Array,
  inRate: number,
  outRate: number = VOICE_SAMPLE_RATE,
): Float32Array {
  if (samples.length === 0) {
    return new Float32Array(0);
  }
  if (!Number.isFinite(inRate) || !Number.isFinite(outRate) || inRate <= 0 || outRate <= 0) {
    return new Float32Array(samples);
  }
  if (Math.round(inRate) === Math.round(outRate)) {
    return new Float32Array(samples);
  }

  const ratio = inRate / outRate;
  const outLength = Math.max(1, Math.round(samples.length / ratio));
  const result = new Float32Array(outLength);

  if (ratio > 1) {
    // Downsample via window averaging (low-pass anti-aliasing).
    let offsetResult = 0;
    let offsetBuffer = 0;
    while (offsetResult < outLength) {
      const nextOffsetBuffer = Math.min(samples.length, Math.round((offsetResult + 1) * ratio));
      let accum = 0;
      let count = 0;
      for (let i = offsetBuffer; i < nextOffsetBuffer; i++) {
        const s = samples[i];
        accum += Number.isFinite(s) ? s : 0;
        count++;
      }
      result[offsetResult] = count > 0 ? accum / count : 0;
      offsetResult++;
      offsetBuffer = nextOffsetBuffer;
    }
    return result;
  }

  // Upsample via linear interpolation.
  for (let i = 0; i < outLength; i++) {
    const pos = i * ratio;
    const idx = Math.floor(pos);
    const frac = pos - idx;
    const a = samples[Math.min(idx, samples.length - 1)] ?? 0;
    const b = samples[Math.min(idx + 1, samples.length - 1)] ?? a;
    result[i] = a + (b - a) * frac;
  }
  return result;
}

/**
 * Encodes mono Float32 PCM samples (`[-1, 1]`) as a standard 44-byte RIFF PCM16 WAV buffer.
 */
export function encodeWAV16kMono(
  samples: Float32Array,
  sampleRate: number = VOICE_SAMPLE_RATE,
): Uint8Array {
  const numSamples = samples.length;
  const dataBytes = numSamples * 2;
  const buffer = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(buffer);

  writeASCII(view, 0, 'RIFF');
  view.setUint32(4, 36 + dataBytes, true);
  writeASCII(view, 8, 'WAVE');
  writeASCII(view, 12, 'fmt ');
  view.setUint32(16, 16, true); // PCM fmt chunk size
  view.setUint16(20, 1, true); // AudioFormat = 1 (PCM)
  view.setUint16(22, 1, true); // NumChannels = 1 (mono)
  view.setUint32(24, sampleRate, true); // SampleRate
  view.setUint32(28, sampleRate * 2, true); // ByteRate = SampleRate * 1 * 16/8
  view.setUint16(32, 2, true); // BlockAlign = 1 * 16/8
  view.setUint16(34, 16, true); // BitsPerSample
  writeASCII(view, 36, 'data');
  view.setUint32(40, dataBytes, true);

  let offset = 44;
  for (let i = 0; i < numSamples; i++) {
    const raw = samples[i];
    const clamped = Number.isFinite(raw) ? Math.max(-1, Math.min(1, raw)) : 0;
    const pcm = clamped < 0 ? Math.round(clamped * 0x8000) : Math.round(clamped * 0x7fff);
    view.setInt16(offset, Math.max(-32768, Math.min(32767, pcm)), true);
    offset += 2;
  }

  return new Uint8Array(buffer);
}

function writeASCII(view: DataView, offset: number, text: string): void {
  for (let i = 0; i < text.length; i++) {
    view.setUint8(offset + i, text.charCodeAt(i));
  }
}

/**
 * Encodes a Uint8Array to standard base64 safely across both browser and Node runtimes,
 * using chunked conversion to avoid call-stack limits on multi-megabyte WAV buffers.
 */
export function bytesToBase64(bytes: Uint8Array): string {
  if (bytes.length === 0) {
    return '';
  }
  if (typeof btoa === 'function') {
    const chunkSize = 0x8000;
    const parts: string[] = [];
    for (let i = 0; i < bytes.length; i += chunkSize) {
      const slice = bytes.subarray(i, Math.min(i + chunkSize, bytes.length));
      let s = '';
      for (let j = 0; j < slice.length; j++) {
        s += String.fromCharCode(slice[j]);
      }
      parts.push(s);
    }
    return btoa(parts.join(''));
  }
  // Node fallback if global btoa is absent.
  return Buffer.from(bytes.buffer, bytes.byteOffset, bytes.byteLength).toString('base64');
}

/**
 * Computes normalized RMS audio amplitude in the range `[0, 1]` for mic waveform feedback
 * and silence detection.
 */
export function computeRMSLevel(samples: Float32Array): number {
  if (samples.length === 0) {
    return 0;
  }
  let sumSq = 0;
  for (let i = 0; i < samples.length; i++) {
    const v = samples[i];
    if (Number.isFinite(v)) {
      sumSq += v * v;
    }
  }
  const rms = Math.sqrt(sumSq / samples.length);
  return Math.max(0, Math.min(1, rms));
}

const WORKLET_PROCESSOR_NAME = 'apex-voice-pcm-processor';
const WORKLET_SOURCE = `
class ApexVoicePCMProcessor extends AudioWorkletProcessor {
  process(inputs) {
    const input = inputs[0];
    if (input && input[0] && input[0].length > 0) {
      this.port.postMessage(new Float32Array(input[0]));
    }
    return true;
  }
}
registerProcessor('${WORKLET_PROCESSOR_NAME}', ApexVoicePCMProcessor);
`;

export interface VoiceAudioCaptureOptions {
  sampleRate?: number;
  silenceThreshold?: number;
  minAudioMs?: number;
  maxAudioMs?: number;
  getUserMedia?: (constraints: MediaStreamConstraints) => Promise<MediaStream>;
  createAudioContext?: () => AudioContext;
}

/**
 * Captures mono microphone PCM audio via Web Audio (`AudioWorkletNode` with
 * `ScriptProcessorNode` fallback), resamples to 16 kHz, and produces RIFF WAV snapshots
 * for live preview and final local transcription.
 */
export class VoiceAudioCapture implements VoiceAudioCaptureLike {
  private readonly targetSampleRate: number;
  private readonly silenceThreshold: number;
  private readonly minAudioMs: number;
  private readonly maxSamples: number;
  private readonly customGetUserMedia?: (constraints: MediaStreamConstraints) => Promise<MediaStream>;
  private readonly customCreateAudioContext?: () => AudioContext;

  private stream: MediaStream | null = null;
  private audioCtx: AudioContext | null = null;
  private sourceNode: MediaStreamAudioSourceNode | null = null;
  private workletNode: AudioWorkletNode | null = null;
  private scriptNode: ScriptProcessorNode | null = null;
  private silentGain: GainNode | null = null;

  private chunks: Float32Array[] = [];
  private totalSamples = 0;
  private currentLevel = 0;
  private peakRMS = 0;
  private startedAt = 0;
  private cancelled = false;
  private active = false;

  constructor(options: VoiceAudioCaptureOptions = {}) {
    this.targetSampleRate = options.sampleRate ?? VOICE_SAMPLE_RATE;
    this.silenceThreshold = options.silenceThreshold ?? DEFAULT_SILENCE_RMS_THRESHOLD;
    this.minAudioMs = options.minAudioMs ?? DEFAULT_MIN_AUDIO_MS;
    const maxAudioMs = options.maxAudioMs ?? DEFAULT_MAX_AUDIO_MS;
    this.maxSamples = Math.max(
      this.targetSampleRate,
      Math.floor((maxAudioMs / 1000) * this.targetSampleRate),
    );
    this.customGetUserMedia = options.getUserMedia;
    this.customCreateAudioContext = options.createAudioContext;
  }

  async start(): Promise<void> {
    this.resetBuffers();
    this.cancelled = false;

    const getUserMedia =
      this.customGetUserMedia ??
      ((constraints: MediaStreamConstraints) => {
        if (typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
          return Promise.reject(new Error('Microphone capture is unavailable in this environment'));
        }
        return navigator.mediaDevices.getUserMedia(constraints);
      });

    const stream = await getUserMedia({
      audio: {
        channelCount: 1,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });

    if (this.cancelled) {
      stopMediaStream(stream);
      return;
    }

    this.stream = stream;

    try {
      const ctx = this.createContext();
      this.audioCtx = ctx;
      if (ctx.state === 'suspended' && typeof ctx.resume === 'function') {
        await ctx.resume();
      }
      if (this.cancelled) {
        this.teardownNodesAndStream();
        return;
      }

      const source = ctx.createMediaStreamSource(stream);
      this.sourceNode = source;

      // Silent sink keeps AudioWorklet / ScriptProcessor active without mic speaker feedback.
      const gain = ctx.createGain();
      gain.gain.value = 0;
      this.silentGain = gain;

      const inputRate = ctx.sampleRate || this.targetSampleRate;
      const attachedWorklet = await this.tryAttachWorklet(ctx, source, gain, inputRate);
      if (this.cancelled) {
        this.teardownNodesAndStream();
        return;
      }
      if (!attachedWorklet) {
        this.attachScriptProcessor(ctx, source, gain, inputRate);
      }

      this.startedAt = Date.now();
      this.active = true;
    } catch (err) {
      this.teardownNodesAndStream();
      throw err;
    }
  }

  private createContext(): AudioContext {
    if (this.customCreateAudioContext) {
      return this.customCreateAudioContext();
    }
    const Ctor =
      typeof AudioContext !== 'undefined'
        ? AudioContext
        : (globalThis as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!Ctor) {
      throw new Error('Web Audio AudioContext is unavailable');
    }
    return new Ctor();
  }

  private async tryAttachWorklet(
    ctx: AudioContext,
    source: MediaStreamAudioSourceNode,
    silentGain: GainNode,
    inputRate: number,
  ): Promise<boolean> {
    if (
      !ctx.audioWorklet ||
      typeof ctx.audioWorklet.addModule !== 'function' ||
      typeof AudioWorkletNode === 'undefined' ||
      typeof Blob === 'undefined' ||
      typeof URL === 'undefined' ||
      typeof URL.createObjectURL !== 'function'
    ) {
      return false;
    }

    const blob = new Blob([WORKLET_SOURCE], { type: 'application/javascript' });
    const blobUrl = URL.createObjectURL(blob);
    try {
      await ctx.audioWorklet.addModule(blobUrl);
      if (this.cancelled) {
        return true;
      }
      const node = new AudioWorkletNode(ctx, WORKLET_PROCESSOR_NAME, {
        numberOfInputs: 1,
        numberOfOutputs: 1,
        channelCount: 1,
      });
      node.port.onmessage = (ev: MessageEvent) => {
        if (ev.data instanceof Float32Array) {
          this.ingestChunk(ev.data, inputRate);
        }
      };
      source.connect(node);
      node.connect(silentGain);
      silentGain.connect(ctx.destination);
      this.workletNode = node;
      return true;
    } catch {
      return false;
    } finally {
      URL.revokeObjectURL(blobUrl);
    }
  }

  private attachScriptProcessor(
    ctx: AudioContext,
    source: MediaStreamAudioSourceNode,
    silentGain: GainNode,
    inputRate: number,
  ): void {
    if (typeof ctx.createScriptProcessor !== 'function') {
      throw new Error('Web Audio capture requires AudioWorkletNode or ScriptProcessorNode');
    }
    const processor = ctx.createScriptProcessor(4096, 1, 1);
    processor.onaudioprocess = (ev: AudioProcessingEvent) => {
      const ch = ev.inputBuffer.getChannelData(0);
      if (ch && ch.length > 0) {
        // Copy buffer because browsers reuse AudioProcessingEvent backing storage.
        this.ingestChunk(new Float32Array(ch), inputRate);
      }
    };
    source.connect(processor);
    processor.connect(silentGain);
    silentGain.connect(ctx.destination);
    this.scriptNode = processor;
  }

  /**
   * Feeds a raw PCM chunk (also callable in unit tests via mocked audio nodes).
   */
  ingestChunk(samples: Float32Array, inputRate: number = this.targetSampleRate): void {
    if (this.cancelled || samples.length === 0) {
      return;
    }
    const rms = computeRMSLevel(samples);
    this.currentLevel = rms;
    if (rms > this.peakRMS) {
      this.peakRMS = rms;
    }

    if (this.totalSamples >= this.maxSamples) {
      return;
    }
    const downsampled = downsampleFloat32(samples, inputRate, this.targetSampleRate);
    if (downsampled.length === 0) {
      return;
    }
    const remaining = this.maxSamples - this.totalSamples;
    const chunk =
      downsampled.length > remaining ? downsampled.subarray(0, remaining) : downsampled;
    this.chunks.push(chunk);
    this.totalSamples += chunk.length;
  }

  getLevel(): number {
    return this.active ? this.currentLevel : 0;
  }

  getDurationMs(): number {
    if (this.totalSamples > 0) {
      return Math.round((this.totalSamples / this.targetSampleRate) * 1000);
    }
    if (this.active && this.startedAt > 0) {
      return Math.max(0, Date.now() - this.startedAt);
    }
    return 0;
  }

  /**
   * Returns a base64-encoded 16 kHz mono WAV snapshot of audio captured so far,
   * or `null` when only silence / insufficient audio exists.
   */
  getSnapshotWAVBase64(): string | null {
    if (this.totalSamples === 0) {
      return null;
    }
    const durationMs = (this.totalSamples / this.targetSampleRate) * 1000;
    if (durationMs < this.minAudioMs || this.peakRMS < this.silenceThreshold) {
      return null;
    }
    const merged = mergeFloat32Chunks(this.chunks, this.totalSamples);
    const wav = encodeWAV16kMono(merged, this.targetSampleRate);
    return bytesToBase64(wav);
  }

  /**
   * Stops microphone capture, releases all MediaStream tracks and AudioContext resources,
   * and returns the final base64 WAV recording (or `null` if silent/empty).
   */
  async stopAndGetWAVBase64(): Promise<string | null> {
    this.active = false;
    const snapshot = this.getSnapshotWAVBase64();
    const ctx = this.audioCtx;
    this.teardownNodesAndStream(false);
    if (ctx && typeof ctx.close === 'function' && ctx.state !== 'closed') {
      await ctx.close().catch(() => {});
    }
    this.resetBuffers();
    return snapshot;
  }

  /**
   * Immediately cancels capture, discards buffered audio, and releases microphone tracks.
   */
  cancel(): void {
    this.cancelled = true;
    this.active = false;
    this.teardownNodesAndStream(true);
    this.resetBuffers();
  }

  private resetBuffers(): void {
    this.chunks = [];
    this.totalSamples = 0;
    this.currentLevel = 0;
    this.peakRMS = 0;
    this.startedAt = 0;
  }

  private teardownNodesAndStream(closeContextAsync: boolean = true): void {
    if (this.workletNode) {
      try {
        this.workletNode.port.onmessage = null;
        this.workletNode.disconnect();
      } catch {
        // ignore disconnect errors during teardown
      }
      this.workletNode = null;
    }
    if (this.scriptNode) {
      try {
        this.scriptNode.onaudioprocess = null;
        this.scriptNode.disconnect();
      } catch {
        // ignore
      }
      this.scriptNode = null;
    }
    if (this.sourceNode) {
      try {
        this.sourceNode.disconnect();
      } catch {
        // ignore
      }
      this.sourceNode = null;
    }
    if (this.silentGain) {
      try {
        this.silentGain.disconnect();
      } catch {
        // ignore
      }
      this.silentGain = null;
    }
    if (this.stream) {
      stopMediaStream(this.stream);
      this.stream = null;
    }
    const ctx = this.audioCtx;
    this.audioCtx = null;
    if (closeContextAsync && ctx && typeof ctx.close === 'function' && ctx.state !== 'closed') {
      void ctx.close().catch(() => {});
    }
  }
}

function stopMediaStream(stream: MediaStream): void {
  if (typeof stream.getTracks === 'function') {
    for (const track of stream.getTracks()) {
      try {
        track.stop();
      } catch {
        // ignore
      }
    }
  }
}

function mergeFloat32Chunks(chunks: Float32Array[], totalLength: number): Float32Array {
  const out = new Float32Array(totalLength);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.length;
  }
  return out;
}

function isSpaceKey(event: SpacePTTKeyEvent): boolean {
  return event.code === 'Space' || event.key === ' ';
}

/**
 * Matches `Ctrl+Shift+Space` (or `Cmd+Shift+Space`) for instant, zero-delay Push-to-Talk
 * from anywhere in the focused pane (including inside a non-empty composer).
 */
export function isInstantPTTShortcut(event: SpacePTTKeyEvent): boolean {
  return (
    isSpaceKey(event) &&
    Boolean(event.shiftKey) &&
    Boolean(event.ctrlKey || event.metaKey) &&
    !event.altKey
  );
}

/**
 * Returns true if `target` is a text/form input element (`input`, `textarea`, `select`,
 * or `contenteditable`). Safe to call in headless Node environments without DOM globals.
 */
export function isEditableTarget(target: EventTarget | null | undefined): boolean {
  if (!target || typeof target !== 'object') {
    return false;
  }
  const el = target as {
    tagName?: string;
    isContentEditable?: boolean;
    getAttribute?: (name: string) => string | null;
    closest?: (selector: string) => unknown;
  };
  const tag = typeof el.tagName === 'string' ? el.tagName.toUpperCase() : '';
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if (el.isContentEditable === true) {
    return true;
  }
  if (typeof el.getAttribute === 'function') {
    const ce = el.getAttribute('contenteditable');
    if (ce === '' || ce === 'true' || ce === 'plaintext-only') {
      return true;
    }
  }
  if (typeof el.closest === 'function') {
    if (el.closest('[contenteditable="true"], [contenteditable=""], .cm-editor')) {
      return true;
    }
  }
  return false;
}

function isTargetActiveComposer(event: SpacePTTKeyEvent, ctx: SpacePTTContext): boolean {
  if (typeof ctx.isTargetComposer === 'boolean') {
    return ctx.isTargetComposer;
  }
  const target = event.target;
  if (!target) {
    return false;
  }
  if (ctx.composerElement && target === ctx.composerElement) {
    return true;
  }
  const el = target as { tagName?: string; dataset?: Record<string, string | undefined> };
  if (typeof el.tagName === 'string' && el.tagName.toUpperCase() === 'TEXTAREA') {
    return el.dataset?.voiceComposer === 'true';
  }
  return false;
}

function readComposerValue(event: SpacePTTKeyEvent, ctx: SpacePTTContext): string {
  if (typeof ctx.composerValue === 'string') {
    return ctx.composerValue;
  }
  const target = event.target as { value?: unknown } | null | undefined;
  if (target && typeof target.value === 'string') {
    return target.value;
  }
  const comp = ctx.composerElement as ({ value?: unknown } | null | undefined);
  if (comp && typeof comp.value === 'string') {
    return comp.value;
  }
  return '';
}

/**
 * Evaluates ApexCode's Push-to-Talk trigger policy:
 * - Ignored when voice is disabled, a modal/palette is open, IME composition is active,
 *   or the event is a key-repeat.
 * - `Ctrl+Shift+Space` / `Cmd+Shift+Space` triggers instant PTT from anywhere (including a
 *   non-empty composer).
 * - Plain hold-Spacebar (no Ctrl/Alt/Meta) is allowed when focus is NOT in an editable element
 *   OR when focus IS in the active chat composer `<textarea>` (whether empty or non-empty;
 *   quick taps and fast key-rollover typing are left untouched, and only the single trigger
 *   space is stripped once the hold delay elapses).
 * - Denied in all other `<input>`/`<textarea>`/`<select>`/`contenteditable` elements.
 */
export function shouldTriggerSpacePTT(event: SpacePTTKeyEvent, ctx: SpacePTTContext): boolean {
  if (!isSpaceKey(event)) {
    return false;
  }
  if (event.repeat || event.isComposing) {
    return false;
  }
  if (!ctx.voiceEnabled || ctx.modalOpen || ctx.paletteOpen) {
    return false;
  }

  if (isInstantPTTShortcut(event)) {
    return true;
  }

  if (event.ctrlKey || event.altKey || event.metaKey) {
    return false;
  }

  const isComposer = isTargetActiveComposer(event, ctx);
  const isEditable =
    typeof ctx.isTargetEditable === 'boolean'
      ? ctx.isTargetEditable
      : isComposer || isEditableTarget(event.target);

  if (!isEditable) {
    return true;
  }
  return isComposer;
}

/**
 * Creates the Push-to-Talk state machine (`idle` -> `holding` -> `recording` -> `transcribing` -> `idle`)
 * with configurable hold delay, periodic single-flight live preview (~1200ms), live mic level
 * updates, and `Escape` cancel.
 */
export function createPTTController(options: PTTControllerOptions): PTTController {
  const previewIntervalMs = options.previewIntervalMs ?? DEFAULT_PREVIEW_INTERVAL_MS;
  const levelPollIntervalMs = options.levelPollIntervalMs ?? DEFAULT_LEVEL_POLL_INTERVAL_MS;
  const captureFactory = options.createCapture ?? (() => new VoiceAudioCapture());

  let state: PTTState = 'idle';
  let level = 0;
  let durationMs = 0;
  let previewText = '';
  let error: string | null = null;

  let holdTimer: ReturnType<typeof setTimeout> | null = null;
  let previewTimer: ReturnType<typeof setInterval> | null = null;
  let levelTimer: ReturnType<typeof setInterval> | null = null;

  let activeCapture: VoiceAudioCaptureLike | null = null;
  let startedFromComposer = false;
  let startedFromEmptyComposer = false;
  let previewInFlight = false;
  let sessionGen = 0;

  function snapshot(): PTTStateSnapshot {
    return { state, level, durationMs, previewText, error };
  }

  function emitState(): void {
    options.onStateChange?.(snapshot());
  }

  function clearTimers(): void {
    if (holdTimer !== null) {
      clearTimeout(holdTimer);
      holdTimer = null;
    }
    if (previewTimer !== null) {
      clearInterval(previewTimer);
      previewTimer = null;
    }
    if (levelTimer !== null) {
      clearInterval(levelTimer);
      levelTimer = null;
    }
  }

  function resetToIdle(nextError: string | null = null): void {
    clearTimers();
    state = 'idle';
    level = 0;
    durationMs = 0;
    previewText = '';
    error = nextError;
    startedFromComposer = false;
    startedFromEmptyComposer = false;
    previewInFlight = false;
    emitState();
  }

  function startRecordingLoops(gen: number): void {
    if (levelPollIntervalMs > 0) {
      levelTimer = setInterval(() => {
        if (gen !== sessionGen || state !== 'recording' || !activeCapture) {
          return;
        }
        level = activeCapture.getLevel();
        durationMs = activeCapture.getDurationMs();
        emitState();
      }, levelPollIntervalMs);
    }

    if (previewIntervalMs > 0) {
      previewTimer = setInterval(() => {
        if (gen !== sessionGen || state !== 'recording' || !activeCapture) {
          return;
        }
        const liveEnabled = options.isLivePreviewEnabled ? options.isLivePreviewEnabled() : true;
        if (!liveEnabled || previewInFlight) {
          return;
        }
        const wavB64 = activeCapture.getSnapshotWAVBase64();
        if (!wavB64) {
          return;
        }
        previewInFlight = true;
        void options
          .transcribe({ audioBase64: wavB64, isPreview: true })
          .then((res) => {
            if (gen !== sessionGen || state !== 'recording') {
              return;
            }
            const text = (res?.text ?? '').trim();
            if (text !== previewText) {
              previewText = text;
              options.onPreviewText?.(text);
              emitState();
            }
          })
          .catch(() => {
            // Preview errors (including superseded cancellations) never interrupt active recording.
          })
          .finally(() => {
            if (gen === sessionGen) {
              previewInFlight = false;
            }
          });
      }, previewIntervalMs);
    }
  }

  async function beginRecording(clearComposerSpace: boolean, clearEmptyComposer: boolean): Promise<void> {
    clearTimers();
    const gen = ++sessionGen;
    const capture = captureFactory();
    activeCapture = capture;
    state = 'recording';
    level = 0;
    durationMs = 0;
    previewText = '';
    error = null;
    previewInFlight = false;

    if (clearComposerSpace) {
      if (options.onClearTriggerSpace) {
        options.onClearTriggerSpace();
      } else if (clearEmptyComposer) {
        options.onClearEmptySpace?.();
      }
    }
    emitState();

    try {
      await capture.start();
    } catch (err) {
      if (gen !== sessionGen) {
        capture.cancel();
        return;
      }
      activeCapture = null;
      const msg = err instanceof Error ? err.message : String(err);
      resetToIdle(msg);
      options.onError?.(msg);
      return;
    }

    if (gen !== sessionGen || state !== 'recording') {
      capture.cancel();
      return;
    }

    startRecordingLoops(gen);
  }

  async function stopAndTranscribe(): Promise<void> {
    if (state === 'holding') {
      clearTimers();
      resetToIdle(null);
      return;
    }
    if (state !== 'recording') {
      return;
    }

    clearTimers();
    const capture = activeCapture;
    activeCapture = null;
    const gen = ++sessionGen;
    state = 'transcribing';
    level = 0;
    previewInFlight = false;
    emitState();

    let wavB64: string | null = null;
    try {
      if (capture) {
        wavB64 = await capture.stopAndGetWAVBase64();
      }
    } catch (err) {
      if (gen !== sessionGen) {
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      resetToIdle(msg);
      options.onError?.(msg);
      return;
    }

    if (gen !== sessionGen) {
      return;
    }
    if (!wavB64) {
      resetToIdle(null);
      return;
    }

    try {
      const res = await options.transcribe({ audioBase64: wavB64, isPreview: false });
      if (gen !== sessionGen) {
        return;
      }
      const finalText = (res?.text ?? '').trim();
      resetToIdle(null);
      if (finalText) {
        options.onFinalTranscript?.(finalText);
      }
    } catch (err) {
      if (gen !== sessionGen) {
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      resetToIdle(msg);
      options.onError?.(msg);
    }
  }

  function cancel(): void {
    sessionGen++;
    clearTimers();
    if (activeCapture) {
      activeCapture.cancel();
      activeCapture = null;
    }
    if (state !== 'idle' || error !== null || previewText !== '') {
      resetToIdle(null);
    }
  }

  function handleKeyDown(event: SpacePTTKeyEvent): boolean {
    if (event.key === 'Escape' && state !== 'idle') {
      event.preventDefault?.();
      cancel();
      return true;
    }

    if (!isSpaceKey(event)) {
      // Fast-typist key rollover guard: any other key pressed while waiting for the Spacebar
      // hold threshold immediately aborts the hold so normal typing is never hijacked.
      if (state === 'holding') {
        clearTimers();
        resetToIdle(null);
      }
      return false;
    }

    // Swallow key-repeat while holding or recording so Space doesn't scroll or insert spaces.
    if (state === 'holding' || state === 'recording') {
      event.preventDefault?.();
      return true;
    }

    if (state !== 'idle') {
      return false;
    }

    const ctx = options.getContext();
    if (!shouldTriggerSpacePTT(event, ctx)) {
      return false;
    }

    if (isInstantPTTShortcut(event)) {
      event.preventDefault?.();
      startedFromComposer = false;
      startedFromEmptyComposer = false;
      void beginRecording(false, false);
      return true;
    }

    const fromComposer = isTargetActiveComposer(event, ctx);
    startedFromComposer = fromComposer;
    startedFromEmptyComposer = fromComposer && readComposerValue(event, ctx).trim() === '';
    state = 'holding';
    error = null;
    previewText = '';
    emitState();

    // Outside editable inputs, prevent default page scroll on Spacebar hold.
    // Inside the composer textarea, allow a quick tap (< holdDelayMs) to type a normal space.
    if (!fromComposer && !isEditableTarget(event.target) && !ctx.isTargetEditable) {
      const tag = (event.target as { tagName?: string } | null)?.tagName?.toUpperCase();
      if (tag !== 'BUTTON' && tag !== 'A') {
        event.preventDefault?.();
      }
    }

    const holdDelayMs = Math.max(0, options.getHoldDelayMs?.() ?? DEFAULT_HOLD_DELAY_MS);
    const holdGen = sessionGen;
    holdTimer = setTimeout(() => {
      holdTimer = null;
      if (holdGen !== sessionGen || state !== 'holding') {
        return;
      }
      void beginRecording(startedFromComposer, startedFromEmptyComposer);
    }, holdDelayMs);

    return true;
  }

  function handleKeyUp(event: SpacePTTKeyEvent): boolean {
    if (!isSpaceKey(event)) {
      return false;
    }
    if (state === 'holding') {
      // Quick tap released before holdDelayMs: cancel cleanly without opening the mic.
      clearTimers();
      resetToIdle(null);
      return false;
    }
    if (state === 'recording') {
      event.preventDefault?.();
      void stopAndTranscribe();
      return true;
    }
    return false;
  }

  async function startManualRecording(): Promise<void> {
    if (state !== 'idle') {
      return;
    }
    startedFromComposer = false;
    startedFromEmptyComposer = false;
    await beginRecording(false, false);
  }

  return {
    getState: snapshot,
    handleKeyDown,
    handleKeyUp,
    startManualRecording,
    stopAndTranscribe,
    cancel,
    destroy: cancel,
  };
}
