import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from "@modelcontextprotocol/ext-apps";

type CompanionState = "idle" | "working" | "asking" | "done" | "error";

type AnchorId =
  | "P_Idle_1"
  | "P_Idle_2"
  | "P_Idle_3"
  | "P_Working_2"
  | "P_Asking_1"
  | "P_Error_1";

interface ClipEdge {
  id: string;
  from: AnchorId;
  to: AnchorId;
  speed: number;
  loop: boolean;
  kind: "sustain" | "transition" | "done";
}

interface StateEvent {
  seq: number;
  state: CompanionState;
  reason?: string;
  toolName?: string;
  detail?: string;
  timestamp: number;
}

interface UserPrefs {
  audioEnabled: boolean;
  whisperEnabled: boolean;
  volume: number;
}

interface AssetManifest {
  baseUrl: string;
  videos: Record<string, string>;
  anchors: Record<string, string>;
  audio: Record<string, string>;
}

interface SnapshotPayload {
  serverOrigin: string;
  event: StateEvent;
  prefs: UserPrefs;
  manifest: AssetManifest;
  pinned?: boolean;
}

// Clean single-anchor sustained loops (P_Working_2 watching starlight astrolabe, P_Asking_1, P_Error_1)
// plus 3-pose organic Idle ring and exact zero-jump transitions.
const CLIPS: ClipEdge[] = [
  // Continuous in-place sustain loops (native <video loop>, ZERO swap, ZERO leg flicker!)
  { id: "working_loop", from: "P_Working_2", to: "P_Working_2", speed: 1.0, loop: true, kind: "sustain" },
  { id: "asking_loop", from: "P_Asking_1", to: "P_Asking_1", speed: 1.0, loop: true, kind: "sustain" },
  { id: "error_loop", from: "P_Error_1", to: "P_Error_1", speed: 1.0, loop: true, kind: "sustain" },

  // Gentle 3-pose Idle ring (pre-buffered zero-flash handoff)
  { id: "idle_1_to_2", from: "P_Idle_1", to: "P_Idle_2", speed: 1.0, loop: false, kind: "sustain" },
  { id: "idle_2_to_3", from: "P_Idle_2", to: "P_Idle_3", speed: 1.0, loop: false, kind: "sustain" },
  { id: "idle_3_to_1", from: "P_Idle_3", to: "P_Idle_1", speed: 1.0, loop: false, kind: "sustain" },

  // Direct zero-detour state transitions
  { id: "idle_to_working_2", from: "P_Idle_1", to: "P_Working_2", speed: 1.5, loop: false, kind: "transition" },
  { id: "working_2_to_done_idle", from: "P_Working_2", to: "P_Idle_1", speed: 1.25, loop: false, kind: "done" },
  { id: "idle_to_asking", from: "P_Idle_1", to: "P_Asking_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "asking_to_idle", from: "P_Asking_1", to: "P_Idle_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "idle_to_error", from: "P_Idle_1", to: "P_Error_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "error_to_idle", from: "P_Error_1", to: "P_Idle_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "working_2_to_asking", from: "P_Working_2", to: "P_Asking_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "asking_to_working_2", from: "P_Asking_1", to: "P_Working_2", speed: 1.5, loop: false, kind: "transition" },
  { id: "working_2_to_error", from: "P_Working_2", to: "P_Error_1", speed: 1.5, loop: false, kind: "transition" },
  { id: "error_to_working_2", from: "P_Error_1", to: "P_Working_2", speed: 1.5, loop: false, kind: "transition" },
];

const STATE_ANCHOR: Record<CompanionState, AnchorId> = {
  idle: "P_Idle_1",
  working: "P_Working_2",
  asking: "P_Asking_1",
  done: "P_Idle_1",
  error: "P_Error_1",
};

const IDLE_ANCHORS: AnchorId[] = ["P_Idle_1", "P_Idle_2", "P_Idle_3"];

const STATE_LABELS: Record<CompanionState, { zh: string; accent: string }> = {
  idle: { zh: "待机", accent: "#8b7cf6" },
  working: { zh: "推演中", accent: "#60a5fa" },
  asking: { zh: "等你决定", accent: "#c084fc" },
  done: { zh: "已完成", accent: "#34d399" },
  error: { zh: "排查异常", accent: "#fb923c" },
};

const IDLE_SIGH_COOLDOWN_MS = 10 * 60 * 1000;
const isPetMode = window.location.pathname === "/pet";

const el = {
  stage: document.getElementById("stage") as HTMLDivElement,
  videoA: document.getElementById("videoA") as HTMLVideoElement,
  videoB: document.getElementById("videoB") as HTMLVideoElement,
  poster: document.getElementById("poster") as HTMLImageElement,
  stateDot: document.getElementById("stateDot") as HTMLSpanElement,
  stateText: document.getElementById("stateText") as HTMLSpanElement,
  detailText: document.getElementById("detailText") as HTMLSpanElement,
  audioBtn: document.getElementById("audioBtn") as HTMLButtonElement,
  whisperBtn: document.getElementById("whisperBtn") as HTMLButtonElement,
  petBtn: document.getElementById("petBtn") as HTMLButtonElement,
  sizeBtn: document.getElementById("sizeBtn") as HTMLButtonElement,
  pinBtn: document.getElementById("pinBtn") as HTMLButtonElement,
  closeBtn: document.getElementById("closeBtn") as HTMLButtonElement,
  refreshBtn: document.getElementById("refreshBtn") as HTMLButtonElement,
  mediaBadge: document.getElementById("mediaBadge") as HTMLSpanElement,
  stateButtons: Array.from(document.querySelectorAll<HTMLButtonElement>("[data-state]")),
};

if (isPetMode) {
  document.body.classList.add("pet-mode");
}

let serverOrigin = isPetMode ? window.location.origin : "";
let manifest: AssetManifest = { baseUrl: "", videos: {}, anchors: {}, audio: {} };
let prefs: UserPrefs = { audioEnabled: true, whisperEnabled: true, volume: 0.85 };
let pinned = true;
let sizeIndex = 1; // 0=s, 1=m, 2=l
const sizePresets: ("s" | "m" | "l")[] = ["s", "m", "l"];

let audioUnlocked = false;
let sse: EventSource | null = null;
let reconnectTimer: number | null = null;

let currentAnchor: AnchorId = "P_Idle_1";
let targetState: CompanionState = "idle";
let activeSlot: "A" | "B" = "A";
let activeClip: ClipEdge | null = null;
let preloadedClipId: string | null = null;
let swapCleanupTimer: number | null = null;
let fallbackTimer: number | null = null;
let playToken = 0;
let lastSeq = 0;

// Audio cooldown & one-shot state
let lastIdleSighAt = 0;
let lastCuedState: CompanionState | null = null;
let activeAudioEl: HTMLAudioElement | null = null;
let pendingWhisperTimer: number | null = null;

const app = isPetMode ? null : new App({ name: "Iris Companion", version: "0.2.0" }, {});

function findEdge(from: AnchorId, to: AnchorId): ClipEdge | undefined {
  return CLIPS.find((c) => c.from === from && c.to === to);
}

function findSustainEdge(anchor: AnchorId, state: CompanionState): ClipEdge | undefined {
  if (state === "idle") {
    const idx = IDLE_ANCHORS.indexOf(anchor);
    if (idx === -1) return undefined;
    const nextAnchor = IDLE_ANCHORS[(idx + 1) % IDLE_ANCHORS.length];
    return findEdge(anchor, nextAnchor);
  }
  const targetAnchor = STATE_ANCHOR[state];
  return CLIPS.find((c) => c.loop && c.from === targetAnchor && c.to === targetAnchor);
}

function findShortestPath(from: AnchorId, goalAnchors: AnchorId[]): ClipEdge[] {
  if (goalAnchors.includes(from)) return [];
  const queue: { node: AnchorId; path: ClipEdge[] }[] = [{ node: from, path: [] }];
  const visited = new Set<AnchorId>([from]);
  while (queue.length > 0) {
    const cur = queue.shift()!;
    for (const edge of CLIPS) {
      if (edge.loop || edge.from !== cur.node || visited.has(edge.to)) continue;
      const nextPath = [...cur.path, edge];
      if (goalAnchors.includes(edge.to)) return nextPath;
      visited.add(edge.to);
      queue.push({ node: edge.to, path: nextPath });
    }
  }
  return [];
}

function updatePoster(anchor: AnchorId): void {
  if (el.stage.classList.contains("has-video")) return;
  const url = manifest.anchors[anchor] || manifest.anchors["P_Idle_1"];
  if (url && el.poster.src !== url) {
    el.poster.src = url;
  }
}

function clearTimers(): void {
  if (fallbackTimer !== null) {
    window.clearTimeout(fallbackTimer);
    fallbackTimer = null;
  }
  if (swapCleanupTimer !== null) {
    window.clearTimeout(swapCleanupTimer);
    swapCleanupTimer = null;
  }
}

function stopAudio(): void {
  if (pendingWhisperTimer !== null) {
    window.clearTimeout(pendingWhisperTimer);
    pendingWhisperTimer = null;
  }
  if (activeAudioEl) {
    activeAudioEl.pause();
    activeAudioEl.currentTime = 0;
    activeAudioEl = null;
  }
}

function playSingleAudio(key: string, gainScale = 1.0): Promise<void> {
  return new Promise((resolve) => {
    if (!prefs.audioEnabled || !audioUnlocked) {
      resolve();
      return;
    }
    const url = manifest.audio[key];
    if (!url) {
      resolve();
      return;
    }
    const audio = new Audio(url);
    audio.volume = Math.max(0, Math.min(1, prefs.volume * gainScale));
    activeAudioEl = audio;
    audio.onended = () => {
      if (activeAudioEl === audio) activeAudioEl = null;
      resolve();
    };
    audio.onerror = () => {
      if (activeAudioEl === audio) activeAudioEl = null;
      resolve();
    };
    audio.play().catch(() => {
      if (activeAudioEl === audio) activeAudioEl = null;
      resolve();
    });
  });
}

async function triggerStateAudio(state: CompanionState): Promise<void> {
  if (!prefs.audioEnabled || !audioUnlocked) return;
  if (state === "working") {
    stopAudio();
    return;
  }
  if (state === "idle") return;

  if ((state === "asking" || state === "error") && lastCuedState === state) {
    return;
  }
  lastCuedState = state;
  stopAudio();

  const zhKey = `zh_v2_${state}`;
  const deKey = `de_${state}`;
  await playSingleAudio(zhKey, 0.95);
  if (prefs.whisperEnabled && manifest.audio[deKey]) {
    pendingWhisperTimer = window.setTimeout(() => {
      pendingWhisperTimer = null;
      void playSingleAudio(deKey, 0.58);
    }, 220);
  }
}

function maybeTriggerIdleSigh(): void {
  if (!prefs.audioEnabled || !prefs.whisperEnabled || !audioUnlocked) return;
  const now = Date.now();
  if (now - lastIdleSighAt < IDLE_SIGH_COOLDOWN_MS) return;
  lastIdleSighAt = now;
  void playSingleAudio("de_idle_sigh", 0.5);
}

function waitFirstPaintedFrame(video: HTMLVideoElement, cb: () => void): void {
  const anyVid = video as HTMLVideoElement & {
    requestVideoFrameCallback?: (fn: () => void) => number;
  };
  if (typeof anyVid.requestVideoFrameCallback === "function") {
    anyVid.requestVideoFrameCallback(() => cb());
  } else {
    window.requestAnimationFrame(() => window.requestAnimationFrame(cb));
  }
}

function preloadNextIdleClip(nextEdge: ClipEdge | undefined): void {
  if (!nextEdge || preloadedClipId === nextEdge.id) return;
  const url = manifest.videos[nextEdge.id];
  if (!url) return;
  const standby = activeSlot === "A" ? el.videoB : el.videoA;
  if (standby.classList.contains("top") || standby.classList.contains("under")) return;
  preloadedClipId = nextEdge.id;
  standby.src = url;
  standby.loop = nextEdge.loop;
  standby.playbackRate = nextEdge.speed;
  standby.load();
}

// Zero-flash top-layer video swap:
// Outgoing layer stays 100% opaque underneath (z-index: 2) while incoming decodes frame 0
// and fades in ON TOP (z-index: 3, opacity 0->1). Outgoing is only hidden AFTER incoming is 100% opaque.
function playClip(edge: ClipEdge): void {
  clearTimers();
  const myToken = ++playToken;
  activeClip = edge;

  if (edge.id === "idle_3_to_1" && targetState === "idle") {
    maybeTriggerIdleSigh();
  }

  const videoUrl = manifest.videos[edge.id];
  if (!videoUrl) {
    updatePoster(edge.to);
    currentAnchor = edge.to;
    if (!edge.loop) {
      fallbackTimer = window.setTimeout(() => {
        if (playToken === myToken) onClipFinished(edge);
      }, 2400);
    }
    return;
  }

  const incoming = activeSlot === "A" ? el.videoB : el.videoA;
  const outgoing = activeSlot === "A" ? el.videoA : el.videoB;

  const alreadyPreloaded = preloadedClipId === edge.id && incoming.readyState >= 2;
  preloadedClipId = null;

  incoming.onended = null;
  incoming.ontimeupdate = null;
  incoming.oncanplay = null;
  incoming.onerror = null;

  if (!alreadyPreloaded) {
    incoming.src = videoUrl;
  }
  incoming.muted = true;
  incoming.playsInline = true;
  incoming.loop = edge.loop;
  incoming.playbackRate = edge.speed;

  // Keep outgoing opaque underneath; stage incoming invisible on top.
  if (outgoing.classList.contains("top")) {
    outgoing.classList.remove("top");
    outgoing.classList.add("under");
  }
  incoming.classList.remove("under", "top", "reveal");
  incoming.classList.add("top");

  const startPlayback = () => {
    if (playToken !== myToken) return;
    incoming.playbackRate = edge.speed;
    incoming
      .play()
      .then(() => {
        if (playToken !== myToken) return;
        waitFirstPaintedFrame(incoming, () => {
          if (playToken !== myToken) return;
          el.stage.classList.add("has-video");
          incoming.classList.add("reveal");
          activeSlot = activeSlot === "A" ? "B" : "A";
          swapCleanupTimer = window.setTimeout(() => {
            if (playToken !== myToken) return;
            outgoing.classList.remove("under", "top", "reveal");
            outgoing.pause();
          }, 200);
        });
      })
      .catch(() => {
        if (playToken !== myToken) return;
        currentAnchor = edge.to;
        if (!edge.loop) {
          fallbackTimer = window.setTimeout(() => onClipFinished(edge), 2000);
        }
      });
  };

  if (!edge.loop) {
    incoming.ontimeupdate = () => {
      if (playToken !== myToken) return;
      if (incoming.duration && incoming.duration - incoming.currentTime < 1.0) {
        if (targetState === "idle" && IDLE_ANCHORS.includes(edge.to)) {
          preloadNextIdleClip(findSustainEdge(edge.to, "idle"));
        }
      }
    };
    incoming.onended = () => {
      incoming.onended = null;
      incoming.ontimeupdate = null;
      if (playToken !== myToken) return;
      currentAnchor = edge.to;
      onClipFinished(edge);
    };
  }

  incoming.onerror = () => {
    incoming.onerror = null;
    if (playToken !== myToken) return;
    currentAnchor = edge.to;
    if (!edge.loop) {
      fallbackTimer = window.setTimeout(() => onClipFinished(edge), 2000);
    }
  };

  if (alreadyPreloaded) {
    startPlayback();
  } else {
    incoming.oncanplay = () => {
      incoming.oncanplay = null;
      startPlayback();
    };
    incoming.load();
  }
}

function onClipFinished(finished: ClipEdge): void {
  if (targetState === "done" && finished.to === "P_Idle_1") {
    targetState = "idle";
    updateBadge("idle", "待机中");
  }
  advanceAnimGraph(false);
}

function advanceAnimGraph(urgentInterrupt: boolean): void {
  // Handle Done: smoothly play P_Working_2 -> P_Idle_1 (or return from Asking/Error) then settle into Idle.
  if (targetState === "done") {
    if (currentAnchor === "P_Working_2") {
      const doneEdge = findEdge("P_Working_2", "P_Idle_1");
      if (doneEdge) {
        playClip(doneEdge);
        return;
      }
    }
    if (!IDLE_ANCHORS.includes(currentAnchor)) {
      const path = findShortestPath(currentAnchor, ["P_Idle_1"]);
      if (path.length > 0) {
        playClip(path[0]);
        return;
      }
    }
    // Already at Idle when Done arrived: play Done celebration clip cleanly if interrupting, else settle Idle.
    const doneEdge = findEdge("P_Working_2", "P_Idle_1");
    if (urgentInterrupt && doneEdge && manifest.videos[doneEdge.id]) {
      playClip(doneEdge);
      return;
    }
    targetState = "idle";
    updateBadge("idle", "待机中");
  }

  // Already in target state's anchor(s): run continuous in-place loop (or next Idle ring segment).
  if (targetState === "idle" && IDLE_ANCHORS.includes(currentAnchor)) {
    const nextIdle = findSustainEdge(currentAnchor, "idle");
    if (nextIdle) {
      playClip(nextIdle);
      return;
    }
  } else if (currentAnchor === STATE_ANCHOR[targetState]) {
    const loopEdge = findSustainEdge(currentAnchor, targetState);
    if (loopEdge) {
      // If already playing this exact continuous native loop, DO NOT restart it!
      if (activeClip?.id === loopEdge.id && activeClip.loop) {
        return;
      }
      playClip(loopEdge);
      return;
    }
  }

  // Transition cleanly from current anchor to target state's primary anchor.
  const goalAnchors: AnchorId[] = targetState === "idle" ? ["P_Idle_1"] : [STATE_ANCHOR[targetState]];
  const path = findShortestPath(currentAnchor, goalAnchors);
  if (path.length > 0) {
    // If we're at P_Idle_2 or P_Idle_3 and an urgent Working/Asking/Error fires, jump directly via P_Idle_1 edge!
    if (urgentInterrupt && IDLE_ANCHORS.includes(currentAnchor) && currentAnchor !== "P_Idle_1") {
      const directFromIdle1 = findEdge("P_Idle_1", goalAnchors[0]);
      if (directFromIdle1) {
        playClip(directFromIdle1);
        return;
      }
    }
    playClip(path[0]);
    return;
  }

  currentAnchor = goalAnchors[0];
  updatePoster(currentAnchor);
}

function updateBadge(state: CompanionState, detail?: string): void {
  const meta = STATE_LABELS[state] || STATE_LABELS.idle;
  el.stateDot.style.background = meta.accent;
  el.stateDot.style.boxShadow = `0 0 10px ${meta.accent}`;
  el.stateText.textContent = meta.zh;
  el.detailText.textContent = detail || "";
  el.stateButtons.forEach((btn) => {
    btn.classList.toggle("active", btn.dataset.state === state);
  });
}

function updateControlsUI(): void {
  if (!audioUnlocked) {
    el.audioBtn.textContent = isPetMode ? "🔇" : "🔇 开启语音";
    el.audioBtn.classList.remove("on");
  } else if (prefs.audioEnabled) {
    el.audioBtn.textContent = isPetMode ? "🔊" : "🔊 语音";
    el.audioBtn.classList.add("on");
  } else {
    el.audioBtn.textContent = isPetMode ? "🔇" : "🔇 静音";
    el.audioBtn.classList.remove("on");
  }
  el.whisperBtn.textContent = isPetMode
    ? prefs.whisperEnabled
      ? "DE"
      : "DE×"
    : prefs.whisperEnabled
      ? "DE 开"
      : "DE 关";
  el.whisperBtn.classList.toggle("on", prefs.whisperEnabled);
  el.pinBtn.classList.toggle("on", pinned);
  el.sizeBtn.textContent = sizePresets[sizeIndex].toUpperCase();

  const vCount = Object.keys(manifest.videos || {}).length;
  el.mediaBadge.textContent = `3渲2 · ${vCount} MP4`;
}

function applyStateEvent(ev: StateEvent, forceSync = false): void {
  if (!ev) return;
  if (!forceSync && ev.seq > 0 && ev.seq <= lastSeq) return;
  if (ev.seq > 0) lastSeq = ev.seq;

  const prevState = targetState;
  targetState = ev.state;
  if (ev.state === "idle" || ev.state === "working") {
    lastCuedState = null;
  }

  updateBadge(ev.state, ev.detail || ev.toolName || "");
  if (!forceSync) {
    void triggerStateAudio(ev.state);
  }

  const changed = ev.state !== prevState;
  if (changed || !activeClip) {
    advanceAnimGraph(changed);
  }
}

function applySnapshot(snap: SnapshotPayload | undefined, forceSync = false): void {
  if (!snap) return;
  if (snap.serverOrigin) serverOrigin = snap.serverOrigin;
  if (snap.manifest) manifest = snap.manifest;
  if (snap.prefs) prefs = snap.prefs;
  if (typeof snap.pinned === "boolean") pinned = snap.pinned;
  updateControlsUI();
  updatePoster(currentAnchor);
  if (snap.event) applyStateEvent(snap.event, forceSync);
  connectSSE();
}

async function fetchSnapshotDirect(): Promise<void> {
  if (isPetMode) {
    const res = await fetch(`${serverOrigin}/state`, { cache: "no-store" });
    if (res.ok) {
      const snap = (await res.json()) as SnapshotPayload;
      applySnapshot(snap, true);
    }
    return;
  }
  if (app) {
    const res = await app.callServerTool({ name: "iris_get_snapshot", arguments: {} });
    applySnapshot(res.structuredContent as unknown as SnapshotPayload, true);
  }
}

function scheduleReconnect(): void {
  if (reconnectTimer !== null) return;
  reconnectTimer = window.setTimeout(async () => {
    reconnectTimer = null;
    try {
      await fetchSnapshotDirect();
    } catch {
      scheduleReconnect();
    }
  }, 1500);
}

function connectSSE(): void {
  if (!serverOrigin) return;
  if (sse) {
    sse.close();
    sse = null;
  }
  sse = new EventSource(`${serverOrigin}/events`);
  sse.addEventListener("state", (msg) => {
    try {
      const ev = JSON.parse((msg as MessageEvent).data) as StateEvent;
      applyStateEvent(ev, false);
    } catch {
      // ignore malformed frames
    }
  });
  sse.onerror = () => {
    if (sse) {
      sse.close();
      sse = null;
    }
    scheduleReconnect();
  };
}

async function savePrefs(): Promise<void> {
  updateControlsUI();
  try {
    if (isPetMode) {
      await fetch(`${serverOrigin}/prefs`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(prefs),
      });
    } else if (app) {
      await app.callServerTool({
        name: "iris_save_prefs",
        arguments: {
          audioEnabled: prefs.audioEnabled,
          whisperEnabled: prefs.whisperEnabled,
          volume: prefs.volume,
        },
      });
    }
  } catch {
    // non-fatal
  }
}

// Drag anywhere on Iris in Floating Desktop Pet mode!
if (isPetMode) {
  el.stage.addEventListener("mousedown", (e) => {
    const target = e.target as HTMLElement | null;
    if (e.button !== 0 || target?.closest("button")) return;
    audioUnlocked = true;
    updateControlsUI();
    void fetch(`${serverOrigin}/pet/drag`, { method: "POST" });
  });
}

el.audioBtn.addEventListener("click", () => {
  if (!audioUnlocked) {
    audioUnlocked = true;
    prefs.audioEnabled = true;
  } else {
    prefs.audioEnabled = !prefs.audioEnabled;
    if (!prefs.audioEnabled) stopAudio();
  }
  void savePrefs();
});

el.whisperBtn.addEventListener("click", () => {
  audioUnlocked = true;
  prefs.whisperEnabled = !prefs.whisperEnabled;
  void savePrefs();
});

el.petBtn.addEventListener("click", async () => {
  try {
    if (app) {
      await app.callServerTool({ name: "open_iris_pet", arguments: {} });
    } else if (serverOrigin) {
      await fetch(`${serverOrigin}/pet/open`, { method: "POST" });
    }
  } catch {
    // non-fatal
  }
});

el.sizeBtn.addEventListener("click", async () => {
  sizeIndex = (sizeIndex + 1) % sizePresets.length;
  const preset = sizePresets[sizeIndex];
  updateControlsUI();
  try {
    await fetch(`${serverOrigin}/pet/size?preset=${preset}`, { method: "POST" });
  } catch {
    // non-fatal
  }
});

el.pinBtn.addEventListener("click", async () => {
  try {
    const res = await fetch(`${serverOrigin}/pet/pin`, { method: "POST" });
    if (res.ok) {
      const data = (await res.json()) as { pinned: boolean };
      pinned = Boolean(data.pinned);
      updateControlsUI();
    }
  } catch {
    // non-fatal
  }
});

el.closeBtn.addEventListener("click", () => {
  void fetch(`${serverOrigin}/pet/close`, { method: "POST" });
});

el.refreshBtn.addEventListener("click", () => {
  void fetchSnapshotDirect();
});

el.stateButtons.forEach((btn) => {
  btn.addEventListener("click", async () => {
    audioUnlocked = true;
    updateControlsUI();
    const state = btn.dataset.state as CompanionState;
    if (!state) return;
    try {
      if (isPetMode) {
        await fetch(`${serverOrigin}/state`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ state, reason: "manual", detail: "手动预览" }),
        });
      } else if (app) {
        await app.callServerTool({
          name: "iris_set_state",
          arguments: { state, detail: "手动预览" },
        });
      }
    } catch {
      applyStateEvent({ seq: lastSeq + 1, state, detail: "本地预览", timestamp: Date.now() });
    }
  });
});

if (app) {
  app.ontoolresult = (result) => {
    applySnapshot(result.structuredContent as unknown as SnapshotPayload, false);
  };
  app.onhostcontextchanged = (ctx) => {
    if (ctx.theme) applyDocumentTheme(ctx.theme);
    if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
  };
}

async function boot(): Promise<void> {
  if (isPetMode) {
    await fetchSnapshotDirect();
    return;
  }
  if (app) {
    await app.connect();
    const ctx = app.getHostContext();
    if (ctx?.theme) applyDocumentTheme(ctx.theme);
    if (ctx?.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
    if (!serverOrigin) {
      try {
        await fetchSnapshotDirect();
      } catch {
        // wait for ontoolresult
      }
    }
  }
}

void boot();
