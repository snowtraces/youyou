import { useCallback, useEffect, useRef, useState } from "react";
import { arrayBufferToBase64, encodeMonoWav16, mergeFloat32Chunks } from "../lib/audio";

export type VoicePhase = "idle" | "starting" | "recording" | "recognizing" | "error";

export interface VoiceState {
  phase: VoicePhase;
  elapsedMs: number;
  errorMessage: string | null;
  needsSetup: boolean;
}

export interface VoiceReadiness {
  ok: boolean;
  message?: string;
  needsSetup?: boolean;
}

interface Capture {
  stream: MediaStream;
  context: AudioContext;
  source: MediaStreamAudioSourceNode;
  processor: ScriptProcessorNode;
  chunks: Float32Array[];
  sampleRate: number;
}

interface Options {
  transcribe: (base64: string) => Promise<string>;
  checkReady: () => Promise<VoiceReadiness>;
  onText: (text: string) => void;
  onError?: (message: string) => void;
}

const INITIAL_STATE: VoiceState = {
  phase: "idle",
  elapsedMs: 0,
  errorMessage: null,
  needsSetup: false,
};

function microphoneErrorMessage(error: unknown): string {
  if (typeof DOMException !== "undefined" && error instanceof DOMException) {
    switch (error.name) {
      case "NotAllowedError":
      case "SecurityError":
        return "麦克风权限被拒绝。请在系统隐私设置中允许呦呦使用麦克风，然后重试。";
      case "NotFoundError":
      case "DevicesNotFoundError":
        return "没有检测到可用的麦克风，请连接设备后重试。";
      case "NotReadableError":
      case "TrackStartError":
        return "麦克风正被其他应用占用，或设备暂时不可用，请关闭占用后重试。";
      case "OverconstrainedError":
      case "ConstraintNotSatisfiedError":
        return "当前麦克风不支持单声道采集约束，请换一个输入设备后重试。";
      case "AbortError":
        return "麦克风启动被中断，请重试。";
      default:
        break;
    }
  }
  if (error instanceof Error && error.message) return error.message;
  return "无法启动麦克风，请检查设备与权限后重试。";
}

/**
 * Records mono Float32 PCM with getUserMedia + AudioContext + ScriptProcessor
 * (4096, 1, 1). On stop it encodes 16-bit WAV at the original sample rate and
 * asks the caller to transcribe it. Results are delivered as text only.
 */
export function useVoiceInput({ transcribe, checkReady, onText, onError }: Options) {
  const [state, setState] = useState<VoiceState>(INITIAL_STATE);
  const captureRef = useRef<Capture | null>(null);
  const runIdRef = useRef(0);
  const mountedRef = useRef(true);
  const startedAtRef = useRef(0);
  const tickerRef = useRef<number | null>(null);
  const callbacksRef = useRef({ transcribe, checkReady, onText, onError });
  callbacksRef.current = { transcribe, checkReady, onText, onError };
  const stateRef = useRef(state);
  stateRef.current = state;

  const stopTicker = useCallback(() => {
    if (tickerRef.current != null) {
      window.clearInterval(tickerRef.current);
      tickerRef.current = null;
    }
  }, []);

  const releaseCapture = useCallback(() => {
    const capture = captureRef.current;
    captureRef.current = null;
    if (!capture) return;
    try {
      capture.processor.onaudioprocess = null;
    } catch {
      // Ignore already-released nodes.
    }
    try {
      capture.source.disconnect();
      capture.processor.disconnect();
    } catch {
      // Disconnect can throw if the context has already closed.
    }
    for (const track of capture.stream.getTracks()) {
      try {
        track.stop();
      } catch {
        // Track may already have ended.
      }
    }
    try {
      void capture.context.close().catch(() => undefined);
    } catch {
      // Ignore close errors during teardown.
    }
  }, []);

  const fail = useCallback((message: string, needsSetup = false) => {
    stopTicker();
    releaseCapture();
    if (!mountedRef.current) return;
    setState({ phase: "error", elapsedMs: 0, errorMessage: message, needsSetup });
    callbacksRef.current.onError?.(message);
  }, [releaseCapture, stopTicker]);

  const beginTicker = useCallback(() => {
    stopTicker();
    startedAtRef.current = Date.now();
    tickerRef.current = window.setInterval(() => {
      if (!mountedRef.current) return;
      setState((prev) => (prev.phase === "recording" ? { ...prev, elapsedMs: Date.now() - startedAtRef.current } : prev));
    }, 200);
  }, [stopTicker]);

  const start = useCallback(async () => {
    const phase = stateRef.current.phase;
    if (phase === "starting" || phase === "recording" || phase === "recognizing") return;
    const runId = ++runIdRef.current;
    releaseCapture();
    stopTicker();
    setState({ phase: "starting", elapsedMs: 0, errorMessage: null, needsSetup: false });

    let stream: MediaStream | null = null;
    let context: AudioContext | null = null;
    try {
      const readiness = await callbacksRef.current.checkReady();
      if (runId !== runIdRef.current || !mountedRef.current) return;
      if (readiness && !readiness.ok) {
        fail(readiness.message || "语音识别当前不可用，请先在设置中完成准备。", Boolean(readiness.needsSetup));
        return;
      }
      if (!navigator.mediaDevices?.getUserMedia) {
        fail("当前环境不支持麦克风采集，请使用桌面应用或通过 localhost / HTTPS 打开页面。", true);
        return;
      }
      stream = await navigator.mediaDevices.getUserMedia({
        audio: {
          channelCount: { ideal: 1 },
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
      });
      if (runId !== runIdRef.current || !mountedRef.current) {
        stream.getTracks().forEach((track) => track.stop());
        return;
      }
      const AudioContextCtor =
        window.AudioContext ??
        (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
      if (!AudioContextCtor) throw new Error("当前环境不支持 AudioContext，无法采集音频。");
      context = new AudioContextCtor();
      if (context.state === "suspended") await context.resume();
      if (runId !== runIdRef.current || !mountedRef.current) {
        stream.getTracks().forEach((track) => track.stop());
        void context.close().catch(() => undefined);
        return;
      }
      const source = context.createMediaStreamSource(stream);
      // Kept at the AudioContext's native rate; no resampling happens here.
      const processor = context.createScriptProcessor(4096, 1, 1);
      const capture: Capture = {
        stream,
        context,
        source,
        processor,
        chunks: [],
        sampleRate: context.sampleRate,
      };
      processor.onaudioprocess = (event: AudioProcessingEvent) => {
        if (runId !== runIdRef.current) return;
        const input = event.inputBuffer.getChannelData(0);
        capture.chunks.push(new Float32Array(input));
        event.outputBuffer.getChannelData(0).fill(0);
      };
      source.connect(processor);
      processor.connect(context.destination);
      captureRef.current = capture;
      // Ownership transferred to captureRef; clear local references so a later
      // error handler does not double-close them.
      stream = null;
      context = null;
      beginTicker();
      setState({ phase: "recording", elapsedMs: 0, errorMessage: null, needsSetup: false });
    } catch (error) {
      if (runId !== runIdRef.current || !mountedRef.current) {
        stream?.getTracks().forEach((track) => track.stop());
        if (context) void context.close().catch(() => undefined);
        return;
      }
      stream?.getTracks().forEach((track) => track.stop());
      if (context) void context.close().catch(() => undefined);
      fail(microphoneErrorMessage(error));
    }
  }, [beginTicker, fail, releaseCapture, stopTicker]);

  const finishRecording = useCallback(async (shouldTranscribe: boolean) => {
    const capture = captureRef.current;
    if (!capture) {
      if (stateRef.current.phase === "starting") {
        runIdRef.current += 1;
        setState(INITIAL_STATE);
      }
      return;
    }
    const runId = runIdRef.current;
    const elapsed = Date.now() - startedAtRef.current;
    const chunks = capture.chunks;
    const sampleRate = capture.sampleRate;
    stopTicker();
    releaseCapture();

    if (!shouldTranscribe) {
      runIdRef.current += 1;
      setState(INITIAL_STATE);
      return;
    }
    if (elapsed < 150 || chunks.length === 0) {
      fail("录音时间太短，请再多说几个字后停止。");
      return;
    }
    setState({ phase: "recognizing", elapsedMs: elapsed, errorMessage: null, needsSetup: false });
    try {
      const wav = encodeMonoWav16(mergeFloat32Chunks(chunks), sampleRate);
      const base64 = arrayBufferToBase64(wav);
      const text = await callbacksRef.current.transcribe(base64);
      if (runId !== runIdRef.current || !mountedRef.current) return;
      if (!text || !text.trim()) throw new Error("没有识别到语音内容，请靠近麦克风再试一次。");
      callbacksRef.current.onText(text.trim());
      setState(INITIAL_STATE);
    } catch (error) {
      if (runId !== runIdRef.current || !mountedRef.current) return;
      fail(error instanceof Error && error.message ? error.message : "语音识别失败，请稍后重试。");
    }
  }, [fail, releaseCapture, stopTicker]);

  const stop = useCallback(() => {
    if (captureRef.current) void finishRecording(true);
  }, [finishRecording]);

  const cancel = useCallback(() => {
    runIdRef.current += 1;
    stopTicker();
    releaseCapture();
    if (mountedRef.current) setState(INITIAL_STATE);
  }, [releaseCapture, stopTicker]);

  const clearError = useCallback(() => {
    if (stateRef.current.phase === "error") setState(INITIAL_STATE);
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      runIdRef.current += 1;
      stopTicker();
      releaseCapture();
    };
  }, [releaseCapture, stopTicker]);

  return { state, start, stop, cancel, clearError };
}
