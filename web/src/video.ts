type VideoHost = {
  t(key: string): string;
  toast(text: string, ms?: number): void;
  wsSend(obj: unknown): boolean;
  state(): {
    paired: boolean;
    sessionKey: CryptoKey | null;
    pairId: string;
    ended: boolean;
    myPub: string;
    peerPub: string | null;
  };
  startVideo(): void;
  next(): void;
  leave(): void;
};
export type VideoApi = {
  prepare(): Promise<boolean>;
  onSearching(): void;
  onSecure(): void;
  onPartnerLeft(): void;
  handleFrame(msg: any): void;
  stop(): void;
};
type Pending = {
  chunks: number;
  iv: Uint8Array;
  parts: (Uint8Array | null)[];
  got: number;
  bytes: number;
  timer: number;
};

let host: VideoHost;
let stream: MediaStream | null = null;
let armed = false;
let modal: HTMLElement | null = null;
let modalDone: ((ok: boolean) => void) | null = null;
let modalKey: ((ev: KeyboardEvent) => void) | null = null;
let stage: HTMLElement | null = null;
let localVideo: HTMLVideoElement | null = null;
let remoteVideo: HTMLVideoElement | null = null;
let waitEl: HTMLElement | null = null;
let soundBtn: HTMLButtonElement | null = null;
let pc: RTCPeerConnection | null = null;
let peerInit: Promise<void> | null = null;
let iceCache: RTCIceServer[] | null = null;
let iceAt = 0;
let connectTimer = 0;
let signalChain: Promise<void> = Promise.resolve();
let pending = new Map<string, Pending>();
let micOn = true;
let camOn = true;
let facing: "user" | "environment" = "user";
let flipping = false;
let videoOpen = false;
let starting = false;
let wired = false;
let lowData = false;
const CHUNK = 6000;
const ICONS: Record<string, string> = {
  mic: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/></svg>',
  micOff: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/><path d="M3 3l18 18"/></svg>',
  cam: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="7" width="12" height="10" rx="2"/><path d="m15 10 6-3v10l-6-3"/></svg>',
  camOff: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="7" width="12" height="10" rx="2"/><path d="m15 10 6-3v10l-6-3"/><path d="M3 3l18 18"/></svg>',
  flip: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 8a8 8 0 0 1 15-2M20 4v4h-4"/><path d="M20 16a8 8 0 0 1-15 2M4 20v-4h4"/></svg>',
  fs: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 3H5a2 2 0 0 0-2 2v3m13-5h3a2 2 0 0 1 2 2v3M8 21H5a2 2 0 0 1-2-2v-3m18 0v3a2 2 0 0 1-2 2h-3"/></svg>',
  sound: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 10v4h4l5 4V6l-5 4H5Z"/><path d="m16 9 5 6m0-6-5 6"/></svg>',
  next: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 5 9 7-9 7V5Z"/><path d="M19 5v14"/></svg>',
  stop: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 14c5-4 11-4 16 0l-2 4-4-2v-3c-2-1-4-1-6 0v3l-4 2-2-4Z"/></svg>',
};

function ensureStyles(): void {
  if (document.getElementById("video-css")) return;
  const l = document.createElement("link");
  l.id = "video-css";
  l.rel = "stylesheet";
  l.href = "/static/video.css?v=0.4.60";
  document.head.appendChild(l);
}
function b64(bytes: Uint8Array): string {
  let s = "";
  for (let i = 0; i < bytes.length; i++) s += String.fromCharCode(bytes[i]);
  return btoa(s);
}
function unb64(s: string): Uint8Array {
  const raw = atob(s);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}
function hexId(): string {
  const b = crypto.getRandomValues(new Uint8Array(8));
  return Array.from(b).map((x) => x.toString(16).padStart(2, "0")).join("");
}
function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls: string, text = ""): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text) e.textContent = text;
  return e;
}

async function getIce(): Promise<RTCIceServer[]> {
  if (iceCache && Date.now() - iceAt < 10 * 60 * 1000) return iceCache;
  const r = await fetch("/turn", { credentials: "same-origin", cache: "no-store" });
  if (!r.ok) throw new Error("turn unavailable");
  const j = await r.json();
  const list = Array.isArray(j.iceServers) ? j.iceServers : j.iceServers ? [j.iceServers] : [];
  if (!list.length) throw new Error("no ice servers");
  iceCache = list;
  iceAt = Date.now();
  return list;
}

function stopLocal(): void {
  armed = false;
  if (stream) {
    for (const tr of stream.getTracks()) tr.stop();
    stream = null;
  }
  if (localVideo) localVideo.srcObject = null;
}
function finishModal(ok: boolean): void {
  if (modalKey) {
    document.removeEventListener("keydown", modalKey);
    modalKey = null;
  }
  if (modal) {
    modal.remove();
    modal = null;
  }
  const done = modalDone;
  modalDone = null;
  if (!ok) stopLocal();
  done?.(ok);
}

function fill(template: string, values: Record<string, string>): string {
  let s = template;
  for (const [k, v] of Object.entries(values)) s = s.replace("{" + k + "}", v);
  return s;
}
function configure(info: { enabled?: boolean; open?: boolean; opens_at?: string; closes_at?: string; timezone?: string; waiting?: number }): void {
  ensureStyles();
  let btn = document.getElementById("video-start") as HTMLButtonElement | null;
  if (!btn) {
    const start = document.getElementById("start");
    if (!start) return;
    btn = el("button", "video-cta");
    btn.id = "video-start";
    btn.type = "button";
    start.after(btn);
  }
  videoOpen = !!(info.enabled && info.open);
  btn.hidden = !info.enabled;
  btn.disabled = !videoOpen;
  const opens = info.opens_at || "20:00";
  const closes = info.closes_at || "23:00";
  const tz = info.timezone || "EAT";
  btn.textContent = videoOpen
    ? (info.waiting && info.waiting > 0
      ? fill(host.t("video.waiting"), { n: String(info.waiting) })
      : host.t("video.night"))
    : fill(host.t("video.opens"), { time: opens });
  if (videoOpen) {
    btn.removeAttribute("title");
    btn.removeAttribute("aria-description");
  } else {
    const hours = fill(host.t("video.hours"), { start: opens, end: closes, tz });
    btn.title = hours;
    btn.setAttribute("aria-description", hours);
  }
  if (!wired) {
    wired = true;
    btn.addEventListener("click", () => void (async () => {
      if (starting || !videoOpen) return;
      starting = true;
      try {
        if (await prepare()) host.startVideo();
      } finally {
        starting = false;
      }
    })());
  }
}

async function prepare(): Promise<boolean> {
  ensureStyles();
  if (stream && armed && !modal) return true;
  try {
    await getIce();
  } catch {
    host.toast(host.t("video.unavailable"));
    return false;
  }
  if (!navigator.mediaDevices?.getUserMedia || typeof RTCPeerConnection === "undefined") {
    host.toast(host.t("video.unavailable"));
    return false;
  }
  let s: MediaStream;
  try {
    s = await navigator.mediaDevices.getUserMedia({
      video: lowData
        ? { width: { ideal: 320 }, height: { ideal: 180 }, frameRate: { max: 15 }, facingMode: facing }
        : { width: { ideal: 640 }, height: { ideal: 360 }, facingMode: facing },
      audio: { echoCancellation: true, noiseSuppression: true },
    });
  } catch (e: any) {
    const name = e?.name || "";
    host.toast(host.t(name === "NotAllowedError" || name === "SecurityError" ? "video.denied" : "video.unavailable"));
    return false;
  }
  stopLocal();
  stream = s;
  armed = true;
  micOn = true;
  camOn = true;
  return await new Promise<boolean>((resolve) => {
    modalDone = resolve;
    const overlay = el("div", "video-modal");
    overlay.setAttribute("role", "dialog");
    overlay.setAttribute("aria-modal", "true");
    overlay.setAttribute("aria-label", host.t("video.night"));
    const box = el("div", "video-modal-box");
    const kicker = el("div", "video-modal-kicker", host.t("video.night"));
    const title = el("div", "video-modal-title", host.t("video.ready"));
    const v = document.createElement("video");
    v.className = "video-modal-preview";
    v.muted = true;
    v.autoplay = true;
    v.playsInline = true;
    v.srcObject = s;
    const copy = el("p", "video-modal-copy", host.t("video.consent"));
    const lowLabel = el("label", "video-low");
    const lowCheck = document.createElement("input");
    lowCheck.type = "checkbox";
    lowCheck.checked = lowData;
    lowLabel.append(lowCheck, document.createTextNode(" " + host.t("video.lowdata")));
    const actions = el("div", "video-modal-actions");
    const cancel = el("button", "video-btn", host.t("video.cancel"));
    cancel.type = "button";
    cancel.addEventListener("click", () => finishModal(false));
    const go = el("button", "video-btn primary", host.t("video.start"));
    go.type = "button";
    go.addEventListener("click", () => {
      lowData = lowCheck.checked;
      finishModal(true);
    });
    actions.append(cancel, go);
    box.append(kicker, title, v, copy, lowLabel, actions);
    overlay.appendChild(box);
    overlay.addEventListener("click", (ev) => { if (ev.target === overlay) finishModal(false); });
    modalKey = (ev) => { if (ev.key === "Escape") finishModal(false); };
    document.addEventListener("keydown", modalKey);
    document.body.appendChild(overlay);
    modal = overlay;
  });
}

function showWait(text: string): void {
  if (!stage || !waitEl) return;
  stage.classList.remove("live");
  waitEl.hidden = false;
  waitEl.textContent = text;
}
function playRemote(): void {
  if (!remoteVideo) return;
  const p = remoteVideo.play();
  if (p && typeof p.catch === "function") {
    p.catch(() => {
      if (!remoteVideo) return;
      remoteVideo.muted = true;
      if (soundBtn) { soundBtn.hidden = false; const it = (soundBtn as any).item as HTMLElement | undefined; if (it) it.hidden = false; }
      remoteVideo.play().catch(() => {});
    });
  }
}
function showLive(): void {
  if (!stage || !waitEl) return;
  stage.classList.add("live");
  waitEl.hidden = true;
  playRemote();
}

function createStage(): void {
  if (stage) return;
  const chatView = document.getElementById("chat-view");
  const messages = document.getElementById("messages");
  if (!chatView || !messages || !stream) return;
  const wrap = el("div", "video-stage");
  wrap.id = "video-stage";
  const remote = document.createElement("video");
  remote.id = "video-remote";
  remote.className = "video-remote";
  remote.autoplay = true;
  remote.playsInline = true;
  const wait = el("div", "video-wait", host.t("video.searching"));
  wait.id = "video-wait";
  const local = document.createElement("video");
  local.id = "video-local";
  local.className = "video-local";
  local.autoplay = true;
  local.muted = true;
  local.playsInline = true;
  local.srcObject = stream;
  local.title = host.t("video.swap");
  local.setAttribute("aria-label", host.t("video.swap"));
  local.dataset.corner = "br";
  remote.dataset.corner = "br";
  let suppressClick = false;
  local.addEventListener("click", () => {
    if (suppressClick) return;
    wrap.classList.toggle("swapped");
  });
  remote.addEventListener("click", () => {
    if (suppressClick || !wrap.classList.contains("swapped")) return;
    wrap.classList.toggle("swapped");
  });
  const pipDraggable = (target: HTMLElement): void => {
    let active = false;
    let moved = false;
    let sx = 0;
    let sy = 0;
    let ox = 0;
    let oy = 0;
    const isSmall = () => (target === local ? !wrap.classList.contains("swapped") : wrap.classList.contains("swapped"));
    target.addEventListener("pointerdown", (ev: PointerEvent) => {
      if (!isSmall() || ev.button !== 0) return;
      const r = target.getBoundingClientRect();
      active = true;
      moved = false;
      sx = ev.clientX;
      sy = ev.clientY;
      ox = ev.clientX - r.left;
      oy = ev.clientY - r.top;
      target.setPointerCapture(ev.pointerId);
      target.classList.add("dragging");
    });
    target.addEventListener("pointermove", (ev: PointerEvent) => {
      if (!active) return;
      if (!moved && Math.hypot(ev.clientX - sx, ev.clientY - sy) < 6) return;
      moved = true;
      const box = wrap.getBoundingClientRect();
      const r = target.getBoundingClientRect();
      const x = Math.max(0, Math.min(box.width - r.width, ev.clientX - box.left - ox));
      const y = Math.max(0, Math.min(box.height - r.height, ev.clientY - box.top - oy));
      target.style.left = x + "px";
      target.style.top = y + "px";
      target.style.right = "auto";
      target.style.bottom = "auto";
      target.style.width = r.width + "px";
      target.style.height = r.height + "px";
    });
    const end = (ev: PointerEvent) => {
      if (!active) return;
      active = false;
      target.classList.remove("dragging");
      if (target.hasPointerCapture(ev.pointerId)) target.releasePointerCapture(ev.pointerId);
      if (!moved) return;
      const box = wrap.getBoundingClientRect();
      const r = target.getBoundingClientRect();
      const cx = r.left + r.width / 2 - box.left;
      const cy = r.top + r.height / 2 - box.top;
      target.dataset.corner = (cy < box.height / 2 ? "t" : "b") + (cx < box.width / 2 ? "l" : "r");
      target.style.left = "";
      target.style.top = "";
      target.style.right = "";
      target.style.bottom = "";
      target.style.width = "";
      target.style.height = "";
      suppressClick = true;
      window.setTimeout(() => { suppressClick = false; }, 80);
      ev.preventDefault();
    };
    target.addEventListener("pointerup", end);
    target.addEventListener("pointercancel", end);
  };
  pipDraggable(local);
  pipDraggable(remote);
  const ctrl = el("div", "video-ctrl");
  const pill = el("div", "ctl-pill");
  ctrl.appendChild(pill);
  const mk = (act: string, key: string, cls = "", showLabel = true) => {
    const item = el("div", "ctl-item");
    const b = el("button", "video-ctl " + cls);
    b.type = "button";
    b.dataset.act = act;
    b.setAttribute("aria-label", host.t(key));
    b.title = host.t(key);
    b.innerHTML = ICONS[act] || "";
    item.appendChild(b);
    if (showLabel) item.appendChild(el("span", "ctl-label", host.t(key)));
    (b as any).item = item;
    pill.appendChild(item);
    return b;
  };
  const micB = mk("mic", "video.mic");
  const camB = mk("cam", "video.cam");
  const flipB = mk("flip", "video.flip");
  const fsB = mk("fs", "video.fullscreen");
  const soundB = mk("sound", "video.sound", "video-sound", false);
  const nextB = mk("next", "video.next", "next");
  const stopB = mk("stop", "video.stop", "stop");
  const hideItem = (b: HTMLButtonElement, on: boolean) => {
    b.hidden = on;
    const it = (b as any).item as HTMLElement | undefined;
    if (it) it.hidden = on;
  };
  hideItem(soundB, true);
  hideItem(flipB, !/Android|iPhone|iPad|iPod/i.test(navigator.userAgent));
  hideItem(fsB, !(document as any).fullscreenEnabled);
  fsB.addEventListener("click", () => {
    if (document.fullscreenElement) {
      void document.exitFullscreen();
    } else if (stage?.requestFullscreen) {
      void stage.requestFullscreen().catch(() => {});
    }
  });
  soundB.addEventListener("click", () => {
    if (!remoteVideo) return;
    remoteVideo.muted = false;
    hideItem(soundB, true);
    void remoteVideo.play().catch(() => {
      remoteVideo!.muted = true;
      hideItem(soundB, false);
    });
  });
  const setPressed = (b: HTMLButtonElement, on: boolean) => {
    b.classList.toggle("off", !on);
    b.setAttribute("aria-pressed", String(on));
  };
  micB.addEventListener("click", () => {
    const tr = stream?.getAudioTracks()[0];
    if (!tr) return;
    micOn = !micOn;
    tr.enabled = micOn;
    micB.innerHTML = ICONS[micOn ? "mic" : "micOff"];
    setPressed(micB, micOn);
  });
  camB.addEventListener("click", () => {
    const tr = stream?.getVideoTracks()[0];
    if (!tr) return;
    camOn = !camOn;
    tr.enabled = camOn;
    camB.innerHTML = ICONS[camOn ? "cam" : "camOff"];
    setPressed(camB, camOn);
  });
  flipB.addEventListener("click", () => void flipCamera());
  nextB.addEventListener("click", () => host.next());
  stopB.addEventListener("click", () => { stop(); host.leave(); });
  setPressed(micB, true);
  setPressed(camB, true);
  wrap.append(remote, wait, local, ctrl);
  chatView.insertBefore(wrap, messages);
  stage = wrap;
  remoteVideo = remote;
  localVideo = local;
  waitEl = wait;
  soundBtn = soundB;
  document.body.classList.add("video-on");
}

function stop(): void {
  finishModal(false);
  closePeer();
  stopLocal();
  if (stage) {
    stage.remove();
    stage = null;
  }
  localVideo = null;
  remoteVideo = null;
  waitEl = null;
  soundBtn = null;
  pending = new Map();
  iceCache = null;
  document.body.classList.remove("video-on");
  document.body.classList.remove("call-standby");
}

function closePeer(): void {
  if (connectTimer) {
    window.clearTimeout(connectTimer);
    connectTimer = 0;
  }
  peerInit = null;
  if (pc) {
    pc.onconnectionstatechange = null;
    pc.oniceconnectionstatechange = null;
    pc.ontrack = null;
    try { pc.close(); } catch { /* ignore */ }
    pc = null;
  }
  if (remoteVideo) {
    remoteVideo.srcObject = null;
    remoteVideo.muted = false;
  }
  if (soundBtn) soundBtn.hidden = true;
  if (stage) stage.classList.remove("live");
  pending.clear();
  signalChain = Promise.resolve();
}

function gatherIce(p: RTCPeerConnection): Promise<void> {
  return new Promise((resolve) => {
    if (p.iceGatheringState === "complete") { resolve(); return; }
    const done = () => {
      p.removeEventListener("icegatheringstatechange", onChange);
      window.clearTimeout(t);
      resolve();
    };
    const onChange = () => { if (p.iceGatheringState === "complete") done(); };
    const t = window.setTimeout(done, 4500);
    p.addEventListener("icegatheringstatechange", onChange);
  });
}

async function sendSignal(payload: unknown, pairId: string, key: CryptoKey): Promise<void> {
  const sid = hexId();
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const plain = new TextEncoder().encode(JSON.stringify(payload));
  const aad = new TextEncoder().encode(pairId + sid);
  const ct = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: aad }, key, plain));
  const chunks = Math.ceil(ct.length / CHUNK);
  if (chunks < 1 || chunks > 32) throw new Error("signal too large");
  if (!host.wsSend({ type: "rtc_start", id: sid, chunks, iv: b64(iv) })) throw new Error("ws closed");
  for (let i = 0; i < chunks; i++) {
    const part = ct.slice(i * CHUNK, (i + 1) * CHUNK);
    if (!host.wsSend({ type: "rtc_chunk", id: sid, seq: i, data: b64(part) })) throw new Error("ws closed");
  }
  host.wsSend({ type: "rtc_end", id: sid });
}

async function beginPeer(pairId: string, key: CryptoKey, myPub: string, peerPub: string | null): Promise<void> {
  if (!stream) return;
  closePeer();
  let servers: RTCIceServer[];
  try {
    servers = await getIce();
  } catch {
    host.toast(host.t("video.unavailable"));
    showWait(host.t("video.unavailable"));
    return;
  }
  const st = host.state();
  if (!st.paired || st.pairId !== pairId || !st.sessionKey) return;
  const p = new RTCPeerConnection({ iceServers: servers, iceTransportPolicy: "relay" });
  pc = p;
  for (const tr of stream.getTracks()) {
    const sender = p.addTrack(tr, stream);
    if (lowData && tr.kind === "video") {
      try {
        const params = sender.getParameters();
        if (!params.encodings || params.encodings.length === 0) (params as any).encodings = [{}];
        params.encodings[0].maxBitrate = 150000;
        void sender.setParameters(params).catch(() => {});
      } catch { /* older browser: browser bitrate adaptation still applies */ }
    }
  }
  p.ontrack = (ev) => {
    if (!remoteVideo) return;
    const [ms] = ev.streams;
    if (ms) remoteVideo.srcObject = ms;
    showLive();
  };
  p.onconnectionstatechange = () => {
    if (p !== pc) return;
    if (p.connectionState === "connected") {
      if (connectTimer) { window.clearTimeout(connectTimer); connectTimer = 0; }
      showLive();
    } else if (p.connectionState === "failed" || p.connectionState === "closed") {
      closePeer();
      if (armed) showWait(host.t("video.failed"));
    }
  };
  p.oniceconnectionstatechange = () => {
    if (p !== pc) return;
    if (p.iceConnectionState === "failed") {
      closePeer();
      if (armed) showWait(host.t("video.failed"));
    }
  };
  showWait(host.t("video.connecting"));
  const initiator = !!peerPub && myPub < peerPub;
  connectTimer = window.setTimeout(() => {
    if (p === pc && p.connectionState !== "connected") {
      closePeer();
      if (armed) showWait(host.t("video.failed"));
    }
  }, 20000);
  if (initiator) {
    try {
      const offer = await p.createOffer();
      await p.setLocalDescription(offer);
      await gatherIce(p);
      if (p !== pc) return;
      const sdp = p.localDescription?.sdp || "";
      if (sdp) await sendSignal({ t: "offer", sdp }, pairId, key);
    } catch {
      if (p === pc) {
        closePeer();
        if (armed) showWait(host.t("video.failed"));
      }
    }
  }
}

async function handleSignal(sig: any): Promise<void> {
  if (!sig || (sig.t !== "offer" && sig.t !== "answer") || typeof sig.sdp !== "string") return;
  let p = pc;
  if (!p) {
    if (peerInit) await peerInit;
    p = pc;
  }
  if (!p) {
    const st = host.state();
    if (!st.paired || !st.sessionKey) return;
    peerInit = beginPeer(st.pairId, st.sessionKey, st.myPub, st.peerPub);
    await peerInit;
    p = pc;
  }
  if (!p) return;
  try {
    if (sig.t === "offer") {
      await p.setRemoteDescription({ type: "offer", sdp: sig.sdp });
      const answer = await p.createAnswer();
      await p.setLocalDescription(answer);
      await gatherIce(p);
      if (p !== pc) return;
      const st = host.state();
      if (!st.sessionKey) return;
      const sdp = p.localDescription?.sdp || "";
      if (sdp) await sendSignal({ t: "answer", sdp }, st.pairId, st.sessionKey);
    } else {
      await p.setRemoteDescription({ type: "answer", sdp: sig.sdp });
    }
  } catch {
    if (p === pc) {
      closePeer();
      if (armed) showWait(host.t("video.failed"));
    }
  }
}

function onSecure(): void {
  if (!armed || !stream) return;
  const st = host.state();
  if (!st.paired || !st.sessionKey) return;
  ensureStyles();
  document.body.classList.remove("call-standby");
  createStage();
  peerInit = beginPeer(st.pairId, st.sessionKey, st.myPub, st.peerPub).catch(() => {
    if (armed) showWait(host.t("video.failed"));
  });
}

function onSearching(): void {
  ensureStyles();
  if (!stream) return;
  createStage();
  document.body.classList.add("call-standby");
  closePeer();
  showWait(host.t("video.searching"));
}

function onPartnerLeft(): void {
  if (!stream) return;
  createStage();
  document.body.classList.add("call-standby");
  closePeer();
  showWait(host.t("video.stranger_left"));
}

function handleFrame(msg: any): void {
  const type = msg?.type;
  if (type === "rtc_start") {
    const id = typeof msg.id === "string" ? msg.id : "";
    const chunks = Number(msg.chunks);
    if (!/^[0-9a-fA-F]{16}$/.test(id) || !Number.isInteger(chunks) || chunks < 1 || chunks > 32 || pending.has(id)) return;
    let iv: Uint8Array;
    try { iv = unb64(String(msg.iv || "")); } catch { return; }
    if (iv.length !== 12) return;
    const timer = window.setTimeout(() => pending.delete(id), 10000);
    pending.set(id, { chunks, iv, parts: new Array(chunks).fill(null), got: 0, bytes: 0, timer });
  } else if (type === "rtc_chunk") {
    const t = pending.get(typeof msg.id === "string" ? msg.id : "");
    const seq = Number(msg.seq);
    if (!t || !Number.isInteger(seq) || seq < 0 || seq >= t.chunks || t.parts[seq]) return;
    let data: Uint8Array;
    try { data = unb64(typeof msg.data === "string" ? msg.data : ""); } catch { return; }
    if (!data.length || t.bytes + data.length > 32 << 10) return;
    t.bytes += data.length;
    t.parts[seq] = data;
    t.got++;
  } else if (type === "rtc_end") {
    const id = typeof msg.id === "string" ? msg.id : "";
    const t = pending.get(id);
    if (!t || t.got !== t.chunks) return;
    window.clearTimeout(t.timer);
    pending.delete(id);
    const pairId = host.state().pairId;
    const key = host.state().sessionKey;
    if (!key || !pairId) return;
    const total = t.parts.reduce((n, p) => n + (p ? p.length : 0), 0);
    const merged = new Uint8Array(total);
    let off = 0;
    for (const part of t.parts) {
      if (!part) return;
      merged.set(part, off);
      off += part.length;
    }
    const aad = new TextEncoder().encode(pairId + id);
    signalChain = signalChain.then(async () => {
      const st = host.state();
      if (!st.sessionKey || st.pairId !== pairId) return;
      const raw = await crypto.subtle.decrypt({ name: "AES-GCM", iv: t.iv, additionalData: aad }, st.sessionKey, merged);
      const sig = JSON.parse(new TextDecoder().decode(raw));
      await handleSignal(sig);
    }).catch(() => {
      host.toast(host.t("video.failed"));
      if (armed && stage) showWait(host.t("video.failed"));
    });
  }
}

async function flipCamera(): Promise<void> {
  if (flipping || !stream) return;
  flipping = true;
  const next = facing === "user" ? "environment" : "user";
  let fresh: MediaStream | null = null;
  try {
    fresh = await navigator.mediaDevices.getUserMedia({
      video: { width: { ideal: 640 }, height: { ideal: 360 }, facingMode: next },
      audio: false,
    });
    const nv = fresh.getVideoTracks()[0];
    if (!nv) throw new Error("no camera");
    const old = stream.getVideoTracks()[0];
    if (old) { stream.removeTrack(old); old.stop(); }
    nv.enabled = camOn;
    stream.addTrack(nv);
    facing = next;
    if (localVideo) localVideo.srcObject = stream;
    if (pc) {
      const sender = pc.getSenders().find((s) => s.track && s.track.kind === "video");
      if (sender) await sender.replaceTrack(nv);
    }
  } catch {
    for (const tr of fresh?.getTracks() || []) tr.stop();
    host.toast(host.t("video.unavailable"));
  } finally {
    flipping = false;
  }
}

function loadConfig(): void {
  const refresh = () => {
    fetch("/config", { credentials: "same-origin" })
      .then((r) => r.json())
      .then((c: any) => configure(c?.video || {}))
      .catch(() => { /* video stays hidden */ });
  };
  refresh();
  window.setInterval(refresh, 30000);
}

export function initVideo(h: VideoHost): VideoApi {
  host = h;
  ensureStyles();
  loadConfig();
  return { prepare, onSearching, onSecure, onPartnerLeft, handleFrame, stop };
}

(window as any).KahalVideo = { initVideo };
