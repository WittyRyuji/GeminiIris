import esbuild from "esbuild";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const outHtml = path.resolve(__dirname, "../../assets/companion.html");

const result = await esbuild.build({
  entryPoints: [path.join(__dirname, "app.ts")],
  bundle: true,
  minify: true,
  format: "esm",
  write: false,
  target: ["es2022"],
});

const jsCode = result.outputFiles[0].text.replace(/<\/script>/gi, "<\\/script>");

const html = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>Iris Companion</title>
<style>
  * { box-sizing: border-box; margin: 0; padding: 0; }
  html, body {
    width: 100%;
    height: 100%;
    overflow: hidden;
    background: linear-gradient(180deg, #5d69b8 0%, #9b99d4 44%, #f4ecf7 78%, #faf5f3 100%);
    font-family: var(--font-sans, "Segoe UI", system-ui, -apple-system, sans-serif);
    color: #1f2233;
    user-select: none;
  }
  body.pet-mode {
    cursor: grab;
  }
  body.pet-mode:active {
    cursor: grabbing;
  }
  .stage {
    position: relative;
    width: 100%;
    height: 100%;
    overflow: hidden;
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .poster-layer {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: cover;
    object-position: center bottom;
    z-index: 1;
    opacity: 1;
    pointer-events: none;
  }
  .stage.has-video .poster-layer {
    opacity: 0;
    visibility: hidden;
  }
  .vid-layer {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: cover;
    object-position: center bottom;
    z-index: 1;
    opacity: 0;
    pointer-events: none;
    will-change: opacity;
  }
  .vid-layer.under {
    z-index: 2;
    opacity: 1;
    transition: none;
  }
  .vid-layer.top {
    z-index: 3;
    opacity: 0;
    transition: opacity 160ms ease-out;
  }
  .vid-layer.top.reveal {
    opacity: 1;
  }
  .hud-top {
    position: absolute;
    top: 8px;
    left: 8px;
    right: 8px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    z-index: 10;
    pointer-events: none;
  }
  .pill {
    pointer-events: auto;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 8px;
    border-radius: 999px;
    background: rgba(20, 22, 38, 0.54);
    backdrop-filter: blur(10px);
    -webkit-backdrop-filter: blur(10px);
    border: 1px solid rgba(255, 255, 255, 0.22);
    color: #f8f7ff;
    font-size: 11px;
    font-weight: 500;
    line-height: 1;
    box-shadow: 0 3px 10px rgba(18, 20, 42, 0.18);
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: #8b7cf6;
    box-shadow: 0 0 10px #8b7cf6;
    flex-shrink: 0;
  }
  .detail {
    color: rgba(235, 232, 255, 0.78);
    max-width: 96px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  body.pet-mode .detail {
    display: none;
  }
  .btn-group {
    display: flex;
    align-items: center;
    gap: 4px;
    pointer-events: auto;
  }
  body.pet-mode .btn-group {
    opacity: 0.12;
    transition: opacity 180ms ease;
  }
  body.pet-mode .stage:hover .btn-group,
  body.pet-mode .btn-group:focus-within {
    opacity: 1;
  }
  button.pill {
    cursor: pointer;
    transition: background 140ms ease, transform 100ms ease, border-color 140ms ease;
  }
  button.pill:hover {
    background: rgba(34, 38, 66, 0.8);
    border-color: rgba(255, 255, 255, 0.45);
  }
  button.pill:active {
    transform: scale(0.95);
  }
  button.pill.on {
    background: rgba(94, 82, 208, 0.74);
    border-color: rgba(226, 220, 255, 0.52);
  }
  .pet-only { display: none; }
  .pane-only { display: inline-flex; }
  body.pet-mode .pet-only { display: inline-flex; }
  body.pet-mode .pane-only { display: none; }

  .hud-bottom {
    position: absolute;
    left: 8px;
    right: 8px;
    bottom: 8px;
    z-index: 10;
    display: flex;
    flex-direction: column;
    gap: 5px;
    opacity: 0;
    transition: opacity 200ms ease;
    pointer-events: none;
  }
  .stage:hover .hud-bottom,
  .hud-bottom:focus-within {
    opacity: 1;
    pointer-events: auto;
  }
  .dock {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: center;
    gap: 4px;
    padding: 5px 6px;
    border-radius: 12px;
    background: rgba(18, 20, 36, 0.64);
    backdrop-filter: blur(12px);
    -webkit-backdrop-filter: blur(12px);
    border: 1px solid rgba(255, 255, 255, 0.2);
  }
  .state-btn {
    cursor: pointer;
    border: 1px solid rgba(255, 255, 255, 0.16);
    background: rgba(255, 255, 255, 0.08);
    color: #f4f2ff;
    border-radius: 999px;
    padding: 3px 7px;
    font-size: 10px;
    font-weight: 500;
    transition: all 140ms ease;
  }
  .state-btn:hover {
    background: rgba(255, 255, 255, 0.22);
  }
  .state-btn.active {
    background: rgba(139, 124, 246, 0.88);
    border-color: rgba(255, 255, 255, 0.65);
  }
  .meta-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 0 3px;
    font-size: 10px;
    color: rgba(255, 255, 255, 0.9);
    text-shadow: 0 1px 3px rgba(0, 0, 0, 0.5);
  }
  .refresh-link {
    cursor: pointer;
    border: none;
    background: transparent;
    color: #e9e4ff;
    font-size: 10px;
    text-decoration: underline;
    padding: 0;
  }
</style>
</head>
<body>
  <div id="stage" class="stage">
    <img id="poster" class="poster-layer" alt="Iris" />
    <video id="videoA" class="vid-layer" muted playsinline preload="auto"></video>
    <video id="videoB" class="vid-layer" muted playsinline preload="auto"></video>

    <div class="hud-top">
      <div class="pill">
        <span id="stateDot" class="dot"></span>
        <span id="stateText">待机</span>
        <span id="detailText" class="detail"></span>
      </div>
      <div class="btn-group">
        <button id="petBtn" class="pill on pane-only" type="button" title="弹出为紧凑悬浮桌宠">📌 弹出桌宠</button>
        <button id="sizeBtn" class="pill pet-only" type="button" title="切换小/中/大尺寸">M</button>
        <button id="pinBtn" class="pill on pet-only" type="button" title="置顶悬浮开关">📌</button>
        <button id="whisperBtn" class="pill on" type="button" title="切换德语小声嘀咕">DE 开</button>
        <button id="audioBtn" class="pill" type="button" title="解锁或开关伴随语音">🔇 开启语音</button>
        <button id="closeBtn" class="pill pet-only" type="button" title="关闭桌宠">×</button>
      </div>
    </div>

    <div class="hud-bottom">
      <div class="meta-row">
        <span id="mediaBadge">初始化中…</span>
        <button id="refreshBtn" class="refresh-link" type="button">刷新</button>
      </div>
      <div class="dock">
        <button class="state-btn active" data-state="idle" type="button">Idle</button>
        <button class="state-btn" data-state="working" type="button">Working</button>
        <button class="state-btn" data-state="asking" type="button">Asking</button>
        <button class="state-btn" data-state="done" type="button">Done</button>
        <button class="state-btn" data-state="error" type="button">Error</button>
      </div>
    </div>
  </div>
  <script type="module">${jsCode}</script>
</body>
</html>`;

fs.mkdirSync(path.dirname(outHtml), { recursive: true });
fs.writeFileSync(outHtml, html, "utf8");
console.log(`Built ${outHtml} (${Buffer.byteLength(html, "utf8")} bytes)`);
