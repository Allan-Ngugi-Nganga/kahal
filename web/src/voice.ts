import { encryptVoiceBytes, decryptVoiceBytes, fromB64, toB64 } from "../crypto";

export type VoiceClip = {
  id: string;
  mime: string;
  durMs: number;
  url: string;
  bars: number[];
  speed: number;
  unsupported: boolean;
};
export type VoiceApi = {
  reset(): void;
  close(): void;
  handleFrame(msg: any): void;
  onTextSent(): void;
  onTextReceived(): void;
  updateChip(): void;
  syncComposer(): void;
  setEnabled(on: boolean): void;
  makeBubble(v: VoiceClip): HTMLElement;
};
type VoiceHost = {
  t(key: string): string;
  toast(text: string, ms?: number): void;
  wsSend(obj: unknown): boolean;
  render(): void;
  getMessages(): { voice?: VoiceClip }[];
  addMessage(msg: { me: boolean; ts: number; voice: VoiceClip }): void;
  state(): { paired: boolean; sessionKey: CryptoKey | null; pairId: string; ended: boolean };
};
type PendingNote = {
  id: string;
  mime: string;
  durMs: number;
  chunks: number;
  iv: string;
  parts: Map<number, Uint8Array>;
  bytes: number;
  timer: number;
};

export function initVoice(host: VoiceHost): VoiceApi {
  const voiceChip = document.getElementById("voice-chip") as HTMLButtonElement;
  const micBtn = document.getElementById("mic-btn") as HTMLButtonElement;
  const recBox = document.getElementById("recording") as HTMLElement;
  const recTime = document.getElementById("rec-time") as HTMLElement;
  const recLevel = document.getElementById("rec-level") as HTMLElement;
  const voiceAudio = document.getElementById("voice-audio") as HTMLAudioElement;
  const input = document.getElementById("message-input") as HTMLInputElement;
  const sendBtn = document.getElementById("send-btn") as HTMLButtonElement;
  const messagesEl = document.getElementById("messages") as HTMLElement;
  const VOICE_MIMES = ["audio/webm;codecs=opus", "audio/mp4", "audio/ogg;codecs=opus"];
  const VOICE_CHUNK = 6000;
  const VOICE_MAX_MS = 30000;
  const VNOTE_MIMES = new Set(VOICE_MIMES);
  const PLAY_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg>';
  const PAUSE_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 5h4v14H6zM14 5h4v14h-4z"/></svg>';
  const t = host.t;
  const showToast = host.toast;
  const wsSend = host.wsSend;

  let voiceAvailable = false;
  let voiceEnabled = false;
  let voiceSelfWaiting = false;
  let composerEnabled = false;
  let textSelfSent = 0;
  let textPeerSent = 0;
  let pendingNotes = new Map<string, PendingNote>();
  let seenVoice = new Set<string>();
  let currentVoiceId = "";
  type RecState = "idle" | "starting" | "recording";
  let recState: RecState = "idle";
  let recToken = 0;
  let recStart = 0;
  let recDown = 0;
  let recStartX = 0;
  let recPointer: number | null = null;
  let recStopOnUp = false;
  let recCancel = false;
  let recStream: MediaStream | null = null;
  let recRecorder: MediaRecorder | null = null;
  let recChunks: Blob[] = [];
  let recTimer = 0;
  let recMaxTimer = 0;
  let recCtx: AudioContext | null = null;
  let recAnalyser: AnalyserNode | null = null;
  let recData: Uint8Array | null = null;
  let recPendingUp = "";

  function fmtVoiceTime(ms: number): string {
    const s = Math.max(0, Math.round(ms / 1000));
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  }
  function findVoice(id: string): VoiceClip | undefined {
    for (const m of host.getMessages()) if (m.voice?.id === id) return m.voice;
    return undefined;
  }
  function makeBubble(v: VoiceClip): HTMLElement {
    const bubble = document.createElement("div");
    bubble.className = "bubble voice-bubble";
    bubble.dataset.voiceId = v.id;
    if (v.unsupported || !v.url) {
      const span = document.createElement("span");
      span.className = "vn-unsupported";
      span.textContent = t("voice.unsupported");
      bubble.appendChild(span);
      return bubble;
    }
    const playing = currentVoiceId === v.id && !voiceAudio.paused;
    if (playing) bubble.classList.add("playing");
    const play = document.createElement("button");
    play.type = "button";
    play.className = "vn-play";
    play.dataset.action = "play";
    play.dataset.voiceId = v.id;
    play.setAttribute("aria-label", t(playing ? "voice.pause" : "voice.play"));
    play.innerHTML = playing ? PAUSE_SVG : PLAY_SVG;
    const wave = document.createElement("div");
    wave.className = "vn-wave";
    wave.setAttribute("aria-hidden", "true");
    for (let i = 0; i < 32; i++) {
      const bar = document.createElement("span");
      bar.className = "vn-bar";
      bar.style.height = `${Math.max(8, Math.min(100, v.bars[i] || 24))}%`;
      bar.style.animationDelay = `${(i % 8) * 0.07}s`;
      wave.appendChild(bar);
    }
    const dur = document.createElement("span");
    dur.className = "vn-dur";
    dur.textContent = fmtVoiceTime(v.durMs);
    const sp = document.createElement("button");
    sp.type = "button";
    sp.className = "vn-speed";
    sp.dataset.action = "speed";
    sp.dataset.voiceId = v.id;
    sp.textContent = `${v.speed}x`;
    bubble.append(play, wave, dur, sp);
    return bubble;
  }
  function syncVoicePlaying(): void {
    const playing = currentVoiceId && !voiceAudio.paused ? currentVoiceId : "";
    document.querySelectorAll<HTMLElement>(".voice-bubble").forEach((bubble) => {
      const on = bubble.dataset.voiceId === playing;
      bubble.classList.toggle("playing", on);
      const btn = bubble.querySelector<HTMLButtonElement>(".vn-play");
      if (btn) {
        btn.innerHTML = on ? PAUSE_SVG : PLAY_SVG;
        btn.setAttribute("aria-label", t(on ? "voice.pause" : "voice.play"));
      }
    });
  }
  function toggleVoice(v: VoiceClip): void {
    if (!v.url || v.unsupported) return;
    if (currentVoiceId === v.id && !voiceAudio.paused) {
      voiceAudio.pause();
      return;
    }
    if (currentVoiceId !== v.id) {
      voiceAudio.pause();
      voiceAudio.src = v.url;
      currentVoiceId = v.id;
    }
    voiceAudio.playbackRate = v.speed;
    const p = voiceAudio.play();
    if (p && typeof p.catch === "function") p.catch(() => markVoiceUnsupported(v));
    syncVoicePlaying();
  }
  function cycleSpeed(v: VoiceClip): void {
    const speeds = [1, 1.5, 2];
    v.speed = speeds[(speeds.indexOf(v.speed) + 1) % speeds.length] || 1;
    if (currentVoiceId === v.id) voiceAudio.playbackRate = v.speed;
    document.querySelectorAll<HTMLButtonElement>(".vn-speed").forEach((btn) => {
      if (btn.dataset.voiceId === v.id) btn.textContent = `${v.speed}x`;
    });
  }
  function markVoiceUnsupported(v: VoiceClip): void {
    if (v.url) {
      try { URL.revokeObjectURL(v.url); } catch { /* ignore */ }
    }
    v.url = "";
    v.bars = [];
    v.unsupported = true;
    if (currentVoiceId === v.id) stopVoicePlayback();
    host.render();
  }
  function stopVoicePlayback(): void {
    try {
      voiceAudio.pause();
      voiceAudio.removeAttribute("src");
      voiceAudio.load();
    } catch { /* ignore */ }
    currentVoiceId = "";
    syncVoicePlaying();
  }
  function cleanupVoice(): void {
    stopVoicePlayback();
    pendingNotes.forEach((n) => window.clearTimeout(n.timer));
    pendingNotes.clear();
    seenVoice.clear();
    for (const m of host.getMessages()) {
      const v = m.voice;
      if (!v) continue;
      if (v.url) {
        try { URL.revokeObjectURL(v.url); } catch { /* ignore */ }
      }
      v.url = "";
      v.bars = [];
      v.unsupported = true;
    }
  }
  async function computeBars(v: VoiceClip, blob: Blob): Promise<void> {
    let bars = new Array(32).fill(24);
    try {
      const AC = (window as any).AudioContext || (window as any).webkitAudioContext;
      if (AC) {
        const ctx = new AC() as AudioContext;
        const buf = await ctx.decodeAudioData(await blob.arrayBuffer());
        try { await ctx.close(); } catch { /* ignore */ }
        const data = buf.getChannelData(0);
        const step = Math.max(1, Math.floor(data.length / 32));
        const vals: number[] = [];
        let max = 0;
        for (let i = 0; i < 32; i++) {
          let sum = 0;
          const start = i * step;
          const end = Math.min(data.length, start + step);
          for (let j = start; j < end; j++) sum += data[j] * data[j];
          const val = Math.sqrt(sum / Math.max(1, end - start));
          vals.push(val);
          if (val > max) max = val;
        }
        if (max > 0) bars = vals.map((x) => Math.round((0.12 + (x / max) * 0.88) * 100));
      }
    } catch { /* keep fallback bars */ }
    if (v.url) {
      v.bars = bars;
      host.render();
    }
  }
  function updateVoiceUI(): void {
    const show = host.state().paired && voiceAvailable;
    voiceChip.hidden = !show;
    if (show) {
      voiceChip.textContent = t(voiceEnabled ? "voice.off" : voiceSelfWaiting ? "voice.waiting" : "voice.allow");
      voiceChip.classList.toggle("on", voiceEnabled);
    }
    syncComposerButtons();
  }
  function syncComposerButtons(): void {
    const st = host.state();
    const on = composerEnabled && st.paired && !!st.sessionKey && !st.ended;
    const hasText = input.value.trim().length > 0;
    const rec = recState !== "idle";
    if (rec) {
      input.hidden = true;
      recBox.hidden = false;
      micBtn.hidden = false;
      sendBtn.hidden = true;
    } else {
      input.hidden = false;
      recBox.hidden = true;
      micBtn.hidden = !(voiceEnabled && on && !hasText);
      sendBtn.hidden = voiceEnabled && on && !hasText;
    }
    micBtn.disabled = !on;
    micBtn.classList.toggle("recording", rec);
    sendBtn.disabled = !on || !hasText || rec;
  }
  function checkVoiceReady(): void {
    if (host.state().paired && textSelfSent >= 3 && textPeerSent >= 3 && !voiceAvailable) {
      voiceAvailable = true;
      updateVoiceUI();
    }
  }
  function stopRecTracks(): void {
    if (recStream) {
      recStream.getTracks().forEach((t) => t.stop());
      recStream = null;
    }
    if (recCtx) {
      try { void recCtx.close(); } catch { /* ignore */ }
      recCtx = null;
    }
    recAnalyser = null;
    recData = null;
  }
  function clearRecTimers(): void {
    if (recTimer) { window.clearInterval(recTimer); recTimer = 0; }
    if (recMaxTimer) { window.clearTimeout(recMaxTimer); recMaxTimer = 0; }
  }
  function resetRecUI(): void {
    recBox.hidden = true;
    input.hidden = false;
    micBtn.classList.remove("recording", "cancel");
    syncComposerButtons();
  }
  function updateRecUI(): void {
    if (recState !== "recording") return;
    const elapsed = Math.min(VOICE_MAX_MS, Date.now() - recStart);
    recTime.textContent = fmtVoiceTime(elapsed);
    if (recAnalyser && recData) {
      recAnalyser.getByteTimeDomainData(recData);
      let sum = 0;
      for (let i = 0; i < recData.length; i += 4) {
        const v = (recData[i] - 128) / 128;
        sum += v * v;
      }
      const rms = Math.sqrt(sum / Math.max(1, recData.length / 4));
      const bars = recLevel.children;
      for (let i = 0; i < bars.length; i++) {
        const h = Math.max(12, Math.min(100, 12 + rms * 240 * (0.6 + 0.25 * (i % 3))));
        (bars[i] as HTMLElement).style.height = `${h}%`;
      }
    }
  }
  function applyRecAction(action: string): void {
    if (action === "cancel") stopRecording(true);
    else if (action === "stop") stopRecording(false);
    else if (action === "tap") recStopOnUp = false;
  }
  function stopRecording(cancel: boolean): void {
    if (recState === "idle") return;
    if (cancel) recCancel = true;
    if (recState === "starting") {
      recToken++;
      recState = "idle";
      clearRecTimers();
      stopRecTracks();
      recChunks = [];
      resetRecUI();
      return;
    }
    if (recCancel) {
      recToken++;
      recState = "idle";
      clearRecTimers();
      stopRecTracks();
      recChunks = [];
      resetRecUI();
      return;
    }
    const rec = recRecorder;
    if (rec && rec.state !== "inactive") {
      try { rec.stop(); } catch { stopRecTracks(); clearRecTimers(); recState = "idle"; recChunks = []; resetRecUI(); }
    } else {
      stopRecTracks();
      clearRecTimers();
      recState = "idle";
      recChunks = [];
      resetRecUI();
    }
  }
  function abortRecording(): void {
    recToken++;
    const rec = recRecorder;
    recRecorder = null;
    if (rec && rec.state !== "inactive") {
      try { rec.stop(); } catch { /* ignore */ }
    }
    recStream?.getTracks().forEach((t) => t.stop());
    recStream = null;
    clearRecTimers();
    if (recCtx) {
      try { void recCtx.close(); } catch { /* ignore */ }
      recCtx = null;
    }
    recAnalyser = null;
    recData = null;
    recChunks = [];
    recState = "idle";
    recStopOnUp = false;
    recCancel = false;
    recPointer = null;
    recPendingUp = "";
    resetRecUI();
  }
  async function beginRecording(): Promise<void> {
    if (recState !== "idle" || !voiceEnabled || !host.state().paired || !host.state().sessionKey) return;
    const token = ++recToken;
    recState = "starting";
    recStopOnUp = false;
    recCancel = false;
    recPendingUp = "";
    try {
      if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === "undefined") throw new Error("recording unavailable");
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true },
      });
      if (token !== recToken || !voiceEnabled || !host.state().paired) {
        stream.getTracks().forEach((t) => t.stop());
        recState = "idle";
        resetRecUI();
        return;
      }
      let mime = "";
      for (const m of VOICE_MIMES) {
        if (MediaRecorder.isTypeSupported && MediaRecorder.isTypeSupported(m)) { mime = m; break; }
      }
      if (!mime) mime = VOICE_MIMES[0];
      const rec = new MediaRecorder(stream, { mimeType: mime, audioBitsPerSecond: 16000 });
      recStream = stream;
      recRecorder = rec;
      recChunks = [];
      rec.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) recChunks.push(ev.data);
      };
      rec.onerror = () => {
        if (token !== recToken) return;
        abortRecording();
        showToast(t("voice.failed"));
      };
      rec.onstop = () => {
        if (token !== recToken) {
          stopRecTracks();
          return;
        }
        const duration = Math.min(VOICE_MAX_MS, Date.now() - recStart);
        const cancelled = recCancel;
        const chunks = recChunks;
        recRecorder = null;
        recChunks = [];
        clearRecTimers();
        stopRecTracks();
        recState = "idle";
        recToken++;
        resetRecUI();
        if (cancelled) return;
        if (duration < 500 || chunks.length === 0) {
          showToast(t("voice.short"));
          return;
        }
        const blob = new Blob(chunks, { type: mime });
        void sendVoiceNote(blob, mime, duration);
      };
      rec.start();
      recStart = Date.now();
      recState = "recording";
      recBox.hidden = false;
      input.hidden = true;
      micBtn.classList.add("recording");
      recTime.textContent = "0:00";
      syncComposerButtons();
      try {
        const AC = (window as any).AudioContext || (window as any).webkitAudioContext;
        if (AC) {
          recCtx = new AC() as AudioContext;
          const source = recCtx.createMediaStreamSource(stream);
          const analyser = recCtx.createAnalyser();
          analyser.fftSize = 256;
          source.connect(analyser);
          recAnalyser = analyser;
          recData = new Uint8Array(analyser.fftSize);
        }
      } catch { /* level meter is optional */ }
      updateRecUI();
      recTimer = window.setInterval(updateRecUI, 100);
      recMaxTimer = window.setTimeout(() => {
        if (recState === "recording") stopRecording(false);
      }, VOICE_MAX_MS);
      if (recPendingUp) {
        const action = recPendingUp;
        recPendingUp = "";
        applyRecAction(action);
      }
    } catch (err) {
      if (token !== recToken) return;
      stopRecTracks();
      clearRecTimers();
      recState = "idle";
      recRecorder = null;
      recChunks = [];
      resetRecUI();
      const name = (err as any)?.name || "";
      showToast(name === "NotAllowedError" || name === "SecurityError" ? t("voice.denied") : t("voice.failed"));
    }
  }
  function micPointerDown(ev: PointerEvent): void {
    if (ev.pointerType === "mouse" && ev.button !== 0) return;
    if (recState === "recording") {
      recStopOnUp = true;
      recPointer = ev.pointerId;
      try { micBtn.setPointerCapture(ev.pointerId); } catch { /* ignore */ }
      return;
    }
    if (recState !== "idle" || !voiceEnabled || !host.state().paired) return;
    ev.preventDefault();
    recPointer = ev.pointerId;
    recStartX = ev.clientX;
    recDown = performance.now();
    recStopOnUp = false;
    recCancel = false;
    recPendingUp = "";
    try { micBtn.setPointerCapture(ev.pointerId); } catch { /* ignore */ }
    void beginRecording();
  }
  function micPointerMove(ev: PointerEvent): void {
    if (recPointer !== ev.pointerId) return;
    if (recState === "starting" || recState === "recording") {
      recCancel = recStartX - ev.clientX > 60;
      micBtn.classList.toggle("cancel", recCancel);
    }
  }
  function micPointerUp(ev: PointerEvent): void {
    if (recPointer !== ev.pointerId) return;
    recPointer = null;
    try { micBtn.releasePointerCapture(ev.pointerId); } catch { /* ignore */ }
    const held = performance.now() - recDown;
    const action = recCancel ? "cancel" : (recState === "recording" && recStopOnUp) ? "stop" : held < 350 ? "tap" : "stop";
    if (recState === "starting") {
      recPendingUp = action;
      return;
    }
    if (recState === "recording") {
      if (action === "stop" || action === "cancel") stopRecording(action === "cancel");
      else {
        recStopOnUp = false;
        micBtn.classList.remove("cancel");
      }
    }
  }
  function micKeyDown(ev: KeyboardEvent): void {
    if (ev.key !== "Enter" && ev.key !== " ") return;
    ev.preventDefault();
    if (recState === "recording") {
      stopRecording(false);
    } else if (recState === "idle" && voiceEnabled && host.state().paired) {
      recDown = performance.now();
      void beginRecording();
    }
  }
  async function sendVoiceNote(blob: Blob, mime: string, durMs: number): Promise<void> {
    const st = host.state();
    const key = st.sessionKey;
    const myPair = st.pairId;
    if (!key || !st.paired || !voiceEnabled) return;
    try {
      const raw = new Uint8Array(await blob.arrayBuffer());
      if (raw.length > (80 << 10)) {
        showToast(t("voice.big"));
        return;
      }
      const idBytes = crypto.getRandomValues(new Uint8Array(8));
      const id = Array.from(idBytes).map((b) => b.toString(16).padStart(2, "0")).join("");
      const iv = crypto.getRandomValues(new Uint8Array(12));
      const aad = new TextEncoder().encode(myPair + id);
      const ct = await encryptVoiceBytes(key, raw, iv, aad);
      const now = host.state();
      if (key !== now.sessionKey || myPair !== now.pairId || !now.paired || !voiceEnabled) return;
      if (ct.length > (80 << 10) || ct.length > VOICE_CHUNK * 12) {
        showToast(t("voice.big"));
        return;
      }
      const chunks = Math.ceil(ct.length / VOICE_CHUNK);
      if (!wsSend({ type: "vn_start", id, mime, dur_ms: durMs, chunks, iv: toB64(iv) })) return;
      for (let seq = 0; seq < chunks; seq++) {
        const part = ct.slice(seq * VOICE_CHUNK, (seq + 1) * VOICE_CHUNK);
        if (!wsSend({ type: "vn_chunk", id, seq, data: toB64(part) })) return;
      }
      if (!wsSend({ type: "vn_end", id })) return;
      const url = URL.createObjectURL(blob);
      const voice: VoiceClip = { id, mime, durMs, url, bars: [], speed: 1, unsupported: false };
      host.addMessage({ me: true, ts: Date.now(), voice });
      host.render();
      void computeBars(voice, blob);
    } catch {
      showToast(t("voice.enc_fail"));
    }
  }
  function onVoiceStart(msg: any): void {
    const st = host.state();
    if (!st.paired || !st.sessionKey) return;
    const id = typeof msg.id === "string" ? msg.id : "";
    const mime = typeof msg.mime === "string" ? msg.mime : "";
    const durMs = Number(msg.dur_ms);
    const chunks = Number(msg.chunks);
    const iv = typeof msg.iv === "string" ? msg.iv : "";
    if (!/^[0-9a-fA-F]{16}$/.test(id) || !VNOTE_MIMES.has(mime)) return;
    if (!Number.isInteger(durMs) || durMs < 0 || durMs > 31000) return;
    if (!Number.isInteger(chunks) || chunks < 1 || chunks > 12) return;
    try {
      if (fromB64(iv).length !== 12) return;
    } catch { return; }
    if (pendingNotes.has(id) || seenVoice.has(id)) return;
    const note: PendingNote = { id, mime, durMs, chunks, iv, parts: new Map(), bytes: 0, timer: 0 };
    note.timer = window.setTimeout(() => { pendingNotes.delete(id); }, 10000);
    pendingNotes.set(id, note);
  }
  function onVoiceChunk(msg: any): void {
    const note = pendingNotes.get(typeof msg.id === "string" ? msg.id : "");
    if (!note || typeof msg.data !== "string") return;
    const seq = Number(msg.seq);
    if (!Number.isInteger(seq) || seq < 0 || seq >= note.chunks || note.parts.has(seq)) return;
    let data: Uint8Array;
    try { data = fromB64(msg.data); } catch { return; }
    if (data.length === 0) return;
    if (note.bytes + data.length > (80 << 10)) {
      window.clearTimeout(note.timer);
      pendingNotes.delete(note.id);
      return;
    }
    note.bytes += data.length;
    note.parts.set(seq, data);
  }
  async function onVoiceEnd(msg: any): Promise<void> {
    const note = pendingNotes.get(typeof msg.id === "string" ? msg.id : "");
    if (!note) return;
    window.clearTimeout(note.timer);
    pendingNotes.delete(note.id);
    if (note.parts.size !== note.chunks) return;
    let total = 0;
    for (let i = 0; i < note.chunks; i++) {
      const part = note.parts.get(i);
      if (!part) return;
      total += part.length;
    }
    const st = host.state();
    const key = st.sessionKey;
    const myPair = st.pairId;
    if (!key || !myPair || !st.paired) return;
    const ct = new Uint8Array(total);
    let off = 0;
    for (let i = 0; i < note.chunks; i++) {
      const part = note.parts.get(i)!;
      ct.set(part, off);
      off += part.length;
    }
    try {
      const plain = await decryptVoiceBytes(key, fromB64(note.iv), ct, new TextEncoder().encode(myPair + note.id));
      const now = host.state();
      if (key !== now.sessionKey || myPair !== now.pairId || !now.paired || seenVoice.has(note.id)) return;
      seenVoice.add(note.id);
      const probe = document.createElement("audio");
      const supported = !!probe.canPlayType(note.mime);
      const voice: VoiceClip = { id: note.id, mime: note.mime, durMs: note.durMs, url: "", bars: [], speed: 1, unsupported: !supported };
      let blob: Blob | null = null;
      if (supported) {
        blob = new Blob([plain], { type: note.mime });
        voice.url = URL.createObjectURL(blob);
      }
      host.addMessage({ me: false, ts: Date.now(), voice });
      host.render();
      if (blob && voice.url) void computeBars(voice, blob);
      if (!supported) showToast(t("voice.unsupported"), 3000);
    } catch {
      showToast(t("toast.decrypt_failed"));
    }
  }
  function handleFrame(msg: any): void {
    const st = host.state();
    switch (msg?.type) {
      case "voice_ready":
        if (st.paired) {
          voiceAvailable = true;
          updateVoiceUI();
        }
        break;
      case "voice_ok":
        if (st.paired) {
          voiceEnabled = Boolean(msg.enabled);
          voiceSelfWaiting = Boolean(msg.you) && !Boolean(msg.peer);
          updateVoiceUI();
        }
        break;
      case "voice_off":
        voiceEnabled = false;
        voiceSelfWaiting = false;
        abortRecording();
        updateVoiceUI();
        break;
      case "vn_start":
        onVoiceStart(msg);
        break;
      case "vn_chunk":
        onVoiceChunk(msg);
        break;
      case "vn_end":
        void onVoiceEnd(msg);
        break;
    }
  }
  function reset(): void {
    cleanupVoice();
    abortRecording();
    textSelfSent = 0;
    textPeerSent = 0;
    voiceAvailable = false;
    voiceEnabled = false;
    voiceSelfWaiting = false;
    updateVoiceUI();
  }
  function close(): void {
    cleanupVoice();
    abortRecording();
  }
  function onTextSent(): void {
    textSelfSent++;
    checkVoiceReady();
  }
  function onTextReceived(): void {
    textPeerSent++;
    checkVoiceReady();
  }
  function setEnabled(on: boolean): void {
    composerEnabled = on;
    syncComposerButtons();
  }

  voiceChip.addEventListener("click", () => {
    const st = host.state();
    if (!st.paired || !voiceAvailable) return;
    if (voiceEnabled) {
      wsSend({ type: "voice_off" });
      return;
    }
    if (!wsSend({ type: "voice_ok" })) {
      showToast(t("chat.connection_lost_short"));
      return;
    }
    voiceSelfWaiting = true;
    updateVoiceUI();
  });
  messagesEl.addEventListener("click", (ev) => {
    const btn = (ev.target as HTMLElement).closest<HTMLButtonElement>("button[data-action]");
    if (!btn) return;
    const v = findVoice(btn.dataset.voiceId || "");
    if (!v) return;
    if (btn.dataset.action === "play") toggleVoice(v);
    else if (btn.dataset.action === "speed") cycleSpeed(v);
  });
  voiceAudio.addEventListener("play", syncVoicePlaying);
  voiceAudio.addEventListener("pause", syncVoicePlaying);
  voiceAudio.addEventListener("ended", () => {
    currentVoiceId = "";
    syncVoicePlaying();
  });
  voiceAudio.addEventListener("error", () => {
    const v = findVoice(currentVoiceId);
    if (v) markVoiceUnsupported(v);
  });
  micBtn.addEventListener("pointerdown", micPointerDown);
  micBtn.addEventListener("pointermove", micPointerMove);
  micBtn.addEventListener("pointerup", micPointerUp);
  micBtn.addEventListener("pointercancel", () => {
    if (recState !== "idle") stopRecording(true);
  });
  micBtn.addEventListener("keydown", micKeyDown);
  window.addEventListener("pagehide", close);
  window.addEventListener("beforeunload", close);

  return { reset, close, handleFrame, onTextSent, onTextReceived, updateChip: updateVoiceUI, syncComposer: syncComposerButtons, setEnabled, makeBubble };
}
