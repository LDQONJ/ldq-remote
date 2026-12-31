const appApi = () => window.go?.main?.App;

function bindModalBackdropDismiss(modalId, onClose) {
  const modal = document.getElementById(modalId);
  if (!modal || typeof onClose !== "function") return () => {};
  const helper = window.LdqModalBackdrop;
  if (helper?.bindBackdropDismiss) {
    return helper.bindBackdropDismiss(modal, onClose);
  }
  const listener = (ev) => {
    if (ev.target === modal) onClose(ev);
  };
  modal.addEventListener("click", listener);
  return () => modal.removeEventListener("click", listener);
}

let currentSnapshot = null;
let currentClientSnap = null;
let formDirty = false;
let toastTimer = null;
let pairingPollTimer = null;
let pairingOpen = false;
let renameTargetFp = "";
let renameSelectedDeviceType = "";
let pairRemoteMode = "pin";
let addDeviceTab = "add-peer";
let pairRemoteInFlight = false;
let editingRemoteProfileId = "";
let editingRemoteSection = "ALL";
let detailCardProfileId = "";
let controlledElapsedTimer = null;
let reControlledExpanded = true;
let ddControlledExpanded = true;
let ddDeleteArmed = false;
let ddDeleteArmTimer = null;
const ddConnectingProfileIds = new Set();
let ddFileConnecting = false;
let ddDetailProbeInFlight = false;
let ddDetailProbeSeq = 0;
let kickingSessionId = "";
let localKickingSessionId = "";
let pfModalProfileId = "";
let pfEditingRuleId = "";
let pfEditingNewRule = false;
let pfEditorDirection = "forward";
let pfStandalonePending = false;
let pfSavingRules = false;
let dmModalProfileId = "";
let dmEditingRuleId = "";
let dmEditingNewRule = false;
let dmTogglePending = false;
let dmSavingRules = false;
let cachedWinFspStatus = null;
let winFspChecking = false;
const announcedPfLoopKeys = new Set();
let pendingTakeoverConfirmFn = null;
let pendingStopServiceConfirmFn = null;
let stopServiceInFlight = false;
const expandedActiveRemoteIds = new Set();
let legacyClientsExpanded = false;
let currentRelayPool = [];
let selectedHostRelayIds = [];
let selectedPairRelayIds = [];
let selectedReRelayIds = [];
let windowVisible = true;
let pollTimer = null;
let pollInFlight = false;
let lastLogRenderText = null;
let lastNicRenderKey = null;
let lastClientsRenderKey = null;
let lastRemoteHostsRenderKey = null;
let hostProbeInFlight = false;
let lastHostProbeAtMs = 0;
let vddGuideErrorText = "";
let vddGuideTab = "testsigning";
let vddGuideTabsAllowed = ["testsigning", "f7", "general"];
let extendOpen = false;
let extendHeaderCheckInFlight = false;
let extendStatus = null;
let extendSubmenuCategory = "";
let extendOfflineExpanded = false;
let extendClearCategoryOnce = false;
let extendMoveWatchTimer = null;
let extendLastWindowPos = "";
let currentUpdateStatus = null;
let updateMirrorInitialized = false;
let updateAdvancedOpen = false;
let extendPlacement = (() => {
  try {
    return localStorage.getItem("ldq_extend_placement") || "right";
  } catch {
    return "right";
  }
})();

const EXTEND_REMOTE_CONTROL_BLOCK_MSG = "本机被控中，无法使用无线副屏功能，请断开远控后尝试。";

function isHostRemoteControlled(snap = currentSnapshot, ext = extendStatus) {
  return Boolean(snap?.remoteControlled || ext?.remoteControlled);
}

const DEFAULT_WIN_WALLPAPER_URL =
  "data:image/svg+xml;utf8," +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 180">
      <defs>
        <linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0%" stop-color="#0b1530"/>
          <stop offset="55%" stop-color="#132b5e"/>
          <stop offset="100%" stop-color="#0a1020"/>
        </linearGradient>
        <radialGradient id="glow1" cx="56%" cy="48%" r="46%">
          <stop offset="0%" stop-color="#38bdf8" stop-opacity="0.72"/>
          <stop offset="55%" stop-color="#2563eb" stop-opacity="0.45"/>
          <stop offset="100%" stop-color="#1e1b4b" stop-opacity="0"/>
        </radialGradient>
        <radialGradient id="glow2" cx="44%" cy="56%" r="38%">
          <stop offset="0%" stop-color="#60a5fa" stop-opacity="0.55"/>
          <stop offset="100%" stop-color="#1d4ed8" stop-opacity="0"/>
        </radialGradient>
      </defs>
      <rect width="320" height="180" fill="url(#bg)"/>
      <circle cx="176" cy="86" r="108" fill="url(#glow1)"/>
      <path d="M95,126 C110,64 164,34 218,58 C246,72 248,112 204,126 C168,137 132,148 95,126 Z" fill="url(#glow2)"/>
      <path d="M122,118 C134,76 172,54 206,72 C226,84 222,112 188,120 C162,126 142,134 122,118 Z" fill="#93c5fd" fill-opacity="0.24"/>
      <path d="M148,110 C158,86 184,74 198,88 C208,98 196,114 176,116 C164,117 155,116 148,110 Z" fill="#e0f2fe" fill-opacity="0.28"/>
    </svg>`
  );

const LINUX_TUX_SVG_PATHS =
  `<path d="M525.2 198.3c-8.6 5.6-15.2 13.8-18.9 23.4-3.8 12.4-3.2 25.6 1.5 37.7 3.9 12.7 11.7 23.8 22.2 31.8 5.4 3.8 11.6 6.2 18.2 7 6.6 0.8 13.2-0.3 19.1-3.3 7-3.9 12.6-10 15.9-17.3 3.2-7.4 5-15.3 5.2-23.3 0.7-10.2-0.6-20.4-3.8-30.1-3.5-10.6-10.3-19.7-19.5-25.9-4.7-3-9.9-5-15.4-5.8-5.5-0.8-11.1-0.2-16.3 1.8-2.9 1.2-5.7 2.7-8.3 4.5" fill="#FFFFFF"/><path d="M810.2 606.5c-5.1-28.3-13.1-56-23.8-82.6-7.3-19.8-17.2-38.6-29.5-55.8-12.4-16.5-28.1-30.4-40.2-47.1-6.4-8.7-11.8-18.4-18.5-26.9-2.7-5.6-5.3-11.2-7.9-16.8-8-17.5-15.3-35.4-24.8-52-1.5-2.6-3.1-5.2-4.6-7.7-1.2-16-2.9-32-3.8-48 0.7-32.1-2-64.3-8.1-95.9-4.2-15.1-10.6-29.6-19-42.8-9.8-15.6-22.4-29.2-37.2-40.1-24.1-17.1-52.9-26.3-82.4-26.4-21.7-0.5-43.2 4.4-62.5 14.4-20.3 11.1-36.7 28.2-47 48.9-9.6 20.9-14.7 43.5-15 66.5-0.8 22.6 1.3 45 2.2 67.6 0.9 23.4 0.4 46.9 2.3 70.3 0.6 7.5 1.5 15 1.5 22.6 0 3.8-0.2 7.6-0.3 11.3l-0.3 0.8c-10.2 17.3-21.5 34-33.8 49.9-8.6 10.9-17.2 21.7-25.9 32.4-11.3 12.7-20.9 26.8-28.5 42-5.1 13.2-9.2 26.8-12.4 40.6l-0.3 1.1c-4.8 15.9-10.8 31.3-18 46.2-0.7 1.4-1.4 2.9-2 4.2-4.3 8.9-8.8 17.8-13.5 26.5l-5.4 10.1c-3.4 6.1-6.4 12.4-9 18.8-1.5 3.9-2.7 7.9-3.4 12-1.3 8.7-0.7 17.5 1.6 25.9 0.5 2.1 1.2 4.2 1.9 6.3 2.2 6.2 4.8 12.3 7.9 18.1 1.4 2.7 2.9 5.3 4.3 8l1.3 1.9c1.4 2.5 2.9 5 4.4 7.4l0.2 0.3c1.7 2.8 3.6 5.5 5.4 8.2l0.3 0.4c1.9 2.6 3.8 5.3 5.8 7.9 7.4 28.9 21 55.8 39.7 79-2.9 5.1-5.5 10.1-8.4 15.1-10.2 14.8-18.6 30.7-25.1 47.4-2.7 8.6-3.4 17.7-1.9 26.6 1.4 9 6 17.1 13 23 4.7 3.6 10.1 6.1 15.8 7.3 5.7 1.2 11.6 1.8 17.5 1.5 22.2-1.7 44.2-6.1 65.4-12.9 12.8-3.4 25.6-6.4 38.6-9 13.5-3.1 27.2-5 41-5.6 3.4 0.1 6.8-0.1 10.1-0.3 9.4 1 18.8 1.4 28.3 1l3.5-0.2c2.4 0.3 4.9 0.4 7.4 0.6 16.6 0.9 33.1 2.6 49.5 5.1 14.4 2.2 28.8 5 43 8.5 21.9 6.6 44.4 11 67.3 12.9 6 0.3 12-0.2 18-1.4 5.9-1.2 11.5-3.8 16.3-7.4 7-5.8 11.6-13.9 13.1-22.9 1.5-8.9 0.8-18-1.9-26.6-6.6-16.7-15.1-32.6-25.5-47.3-3.6-6.1-7-12.4-10.6-18.5 15.5-17.3 29.2-36.3 40.7-56.5 7 0.4 13.9-0.4 20.6-2.6 17.5-5.9 32.7-17.3 43.3-32.5 3.2-4.5 5.7-9.5 7.2-14.8 6.9-10.7 11.6-22.7 13.8-35.3 3.2-20.8 2.7-42.1-1.5-62.7h-0.2z m0 0" fill="#020204"/><path d="M425.6 323.2c-3.1 4-5.3 8.7-6.4 13.6-1.1 4.9-1.8 10-1.9 15 0.3 10.1-0.5 20.2-2.5 30.1-3.5 10.3-8.8 19.8-15.6 28.3-11.7 14.7-20.9 31.2-27.2 48.8-3.2 10.9-4.3 22.3-3.1 33.7-12.1 17.9-22.6 36.9-31.3 56.7-13.4 29.9-22 61.8-25.5 94.4-4.3 40.1 1.6 80.6 17 117.8 11.3 26.8 28.5 50.8 50.3 70.1 11.2 9.7 23.5 17.9 36.7 24.4 46.7 22.8 101.4 22.3 147.6-1.4 23.1-13.5 44.2-30.2 62.6-49.5 11.9-10.8 22.5-22.9 31.8-36.1 15.5-26.9 24.6-57.1 26.5-88.1 9.6-53.6 3.7-108.8-16.9-159.2-8.1-16.8-18.8-32.2-31.8-45.6a252.5 252.5 0 0 0-20.2-68c-7.2-15.5-15.9-30.3-22.6-46.2-2.7-6.5-5.1-13.1-8.1-19.4-2.9-6.4-6.9-12.3-11.8-17.3-5.3-4.9-11.6-8.6-18.5-10.7-6.9-2.2-14-3.4-21.2-3.6-14.4-0.7-28.9 1.1-43.1 0.6-11.5-0.5-22.8-2.5-34.3-1.8-5.7 0.3-11.4 1.4-16.7 3.5-5.4 2.1-10.1 5.5-13.8 10m4.6-125.1c-5.4 0.4-10.5 2.7-14.4 6.4-3.9 3.7-6.8 8.4-8.4 13.5-2.7 10.4-3.4 21.3-1.9 32 0.2 9.7 1.9 19.4 5.1 28.6 1.8 4.5 4.4 8.7 7.8 12.2 3.4 3.5 7.7 6.1 12.4 7.3 4.5 1.1 9.2 0.9 13.5-0.5 4.3-1.4 8.3-3.8 11.5-7 4.7-4.8 8.1-10.7 9.8-17.1 1.7-6.4 2.5-13.1 2.3-19.8 0-8.3-1.3-16.6-3.8-24.6s-6.8-15.3-12.6-21.4c-2.8-2.9-6-5.4-9.6-7.2-3.7-1.7-7.7-2.6-11.7-2.4m95 0c-8.6 5.6-15.2 13.8-18.9 23.4-3.8 12.4-3.2 25.6 1.5 37.7 3.9 12.7 11.7 23.8 22.2 31.8 5.4 3.8 11.6 6.2 18.2 7 6.6 0.8 13.2-0.3 19.1-3.3 7-3.9 12.6-10 15.9-17.3 3.2-7.4 5-15.3 5.2-23.3 0.7-10.2-0.6-20.4-3.8-30.1-3.5-10.6-10.3-19.7-19.5-25.9-4.7-3-9.9-5-15.4-5.8-5.5-0.8-11.1-0.2-16.3 1.8-2.9 1.2-5.7 2.7-8.3 4.5" fill="#FFFFFF"/><path d="M544.5 223.6c-3.2 0.2-6.2 1.2-8.9 2.9s-5 4-6.8 6.6c-3.4 5.3-5.3 11.5-5.4 17.9-0.3 4.7 0.4 9.5 1.9 14s4.3 8.5 7.9 11.5c3.8 3.1 8.4 4.9 13.3 5.2 4.9 0.2 9.7-1.1 13.7-3.9 3.2-2.3 5.8-5.2 7.6-8.7 1.8-3.4 2.9-7.2 3.4-11 1-6.8-0.2-13.8-3.2-19.9-3.1-6.2-8.4-10.9-14.8-13.4-2.8-1.1-5.7-1.5-8.7-1.4" fill="#020204"/><path d="M430.2 198.3c-5.4 0.4-10.5 2.7-14.4 6.4-3.9 3.7-6.8 8.4-8.4 13.5-2.7 10.4-3.4 21.3-1.9 32 0.2 9.7 1.9 19.4 5.1 28.6 1.8 4.6 4.4 8.7 7.8 12.2 3.4 3.5 7.7 6.1 12.4 7.3 4.5 1.1 9.2 0.9 13.5-0.5 4.3-1.4 8.3-3.8 11.5-7 4.7-4.8 8.1-10.7 9.8-17.1 1.7-6.4 2.5-13.1 2.3-19.8 0-8.3-1.3-16.6-3.8-24.6s-6.8-15.3-12.6-21.4c-2.8-2.9-6-5.4-9.6-7.2-3.7-1.7-7.7-2.6-11.7-2.4" fill="#FFFFFF"/><path d="M417.3 242.8c-1.3 6.7-1 13.7 1.1 20.2 1.6 4.3 4 8.2 7.2 11.5 2 2.2 4.3 4.1 7 5.4 2.7 1.4 5.7 1.8 8.7 1.1 2.7-0.7 5-2.3 6.7-4.5 1.7-2.2 2.9-4.7 3.7-7.3 2.3-7.8 2.1-16.1-0.4-23.9-1.6-5.7-4.7-10.9-9.1-14.8-2.1-1.8-4.7-3.2-7.4-3.9-2.8-0.7-5.7-0.5-8.4 0.7-2.8 1.4-5.1 3.7-6.5 6.5-1.4 2.8-2.3 5.8-2.7 8.9" fill="#020204"/><path d="M404.6 326.9c0.2 0.9 0.5 1.8 1 2.5 0.9 1.4 2 2.5 3.4 3.4 1.3 0.9 2.6 1.7 3.9 2.5 6.9 4.7 13 10.5 17.9 17.3 6 9.4 13.5 17.8 22 25 6.5 4.5 14.1 7.2 22 7.9 9.2 0.7 18.5-0.4 27.4-3.2 8.2-2.4 16.1-5.8 23.5-10.3 12.7-10.2 26.3-19.2 40.7-26.7 3.4-1.2 6.8-2.1 10-3.6 3.3-1.4 6.1-3.8 7.8-7 1.1-3.2 1.8-6.6 1.9-10 0.5-3.6 1.7-7.1 2.3-10.7 0.8-3.6 0.5-7.3-0.8-10.8-1.4-2.7-3.6-4.9-6.3-6.3-2.7-1.3-5.7-2.1-8.7-2.2-6.1 0.2-12.1 0.8-18 1.8-8 0.7-16-0.3-24 0-9.9 0.3-19.8 2.5-29.8 2.9-11.4 0.6-22.7-1.2-34.1-1.7-4.9-0.3-9.9-0.1-14.8 0.7-4.9 0.7-9.6 2.5-13.7 5.3-3.8 3-7.3 6.2-10.7 9.6-1.8 1.6-3.8 3-5.9 4.1-2.2 1.1-4.5 1.7-7 1.6-1.2-0.2-2.5-0.2-3.7 0-0.7 0.3-1.4 0.7-1.9 1.2l-1.5 1.8c-1 1.5-1.9 3.1-2.6 4.7" fill="#D99A03"/><path d="M429.7 301.7c-4 2.4-7.9 5-11.8 7.7-2.1 1.3-3.8 3-5.1 5.1-0.7 1.6-1 3.3-0.9 5 0.1 1.7 0.1 3.4 0 5.1-0.1 1.1-0.5 2.3-0.5 3.5 0 0.6 0 1.2 0.2 1.7 0.2 0.6 0.4 1.1 0.8 1.5 0.5 0.5 1.2 0.9 2 1.1 0.7 0.2 1.5 0.3 2.3 0.5 3.5 1 6.7 2.9 9.3 5.4 2.7 2.4 5.1 5.2 8 7.5 8 6 17.7 9.1 27.6 9 9.9-0.2 19.7-1.6 29.2-4.1 7.5-1.6 14.9-3.6 22.1-6.1 11.2-4.2 21.5-10.3 30.4-18.2 3.9-3.8 8-7.2 12.4-10.3 4-2.5 8.7-4.2 12.7-6.6 0.4-0.2 0.7-0.5 1.1-0.7 0.3-0.3 0.6-0.6 0.8-1 0.3-0.7 0.3-1.5 0-2.2-0.2-0.7-0.5-1.3-0.9-1.8-0.5-0.6-1.1-1.2-1.7-1.7-4.6-3.4-10.1-5.3-15.8-5.5-5.8-0.4-11.3 0-16.9-1.1-5.2-1.1-10.3-2.6-15.3-4.4-5.3-1.7-10.7-3-16.3-3.9-13-2.1-26.2-1.8-39.1 1-12.1 2.7-23.8 7.3-34.6 13.5" fill="#604405"/><path d="M428.4 288.1c-5.8 3.9-11 8.7-15.5 14.1-2.6 3-4.7 6.5-6.1 10.3-0.9 3-1.5 6.1-2 9.2-0.3 1.1-0.5 2.3-0.5 3.5 0 0.6 0.1 1.2 0.3 1.7 0.2 0.6 0.5 1.1 0.9 1.5 0.7 0.7 1.6 1.1 2.6 1.3 0.9 0.2 1.9 0.2 2.9 0.3 4.4 0.7 8.5 2.5 12.1 5.1 3.6 2.5 7 5.4 10.7 7.8 8.4 5 18 7.7 27.8 7.9 9.8 0.2 19.5-0.8 29-2.9 7.6-1.4 15.1-3.5 22.4-6.3 10.9-4.7 21.1-10.8 30.4-18.2 4.3-3.2 8.5-6.6 12.4-10.3 1.3-1.3 2.6-2.6 4-3.8 1.4-1.2 3-2.1 4.7-2.7 2.7-0.7 5.5-0.8 8.3-0.1 2 0.5 4.1 0.7 6.2 0.7 1.1 0 2.1-0.2 3.1-0.5 1-0.4 1.9-1 2.5-1.8 0.9-1.1 1.3-2.4 1.3-3.8s-0.4-2.7-1.1-3.9c-1.5-2.3-3.8-4.1-6.3-5.1-3.5-1.4-7.1-2.5-10.8-3.2-11.3-2.7-22.3-6.7-32.7-11.9-5.2-2.6-10.1-5.4-15.3-8.1-5.2-2.9-10.6-5.4-16.2-7.2-12.9-3.5-26.6-2.9-39.1 1.8-14 4.9-26.5 13.4-36.1 24.7" fill="#F5BD0C"/><path d="M493.5 272.2c0.7 2.3 4.3 1.9 6.4 2.9 2.1 1 3.3 2.9 5.3 3.1 2.1 0.2 5-0.7 5.3-2.6 0.4-2.6-3.4-4.2-5.8-5.1-3.2-1.5-6.8-1.6-10-0.2-0.7 0.3-1.4 1.2-1.2 1.9z m-34.4-1.2c-2.7-0.9-7.1 3.8-5.8 6.3 0.4 0.7 1.6 1.5 2.4 1.1 0.8-0.4 2.3-3.1 3.6-4 1-0.8 0.8-3.1-0.2-3.4z m0 0" fill="#CD8907"/><path d="M887.7 829.8c-2 5.2-4.9 10-8.5 14.3-8.4 9-18.6 16.2-29.8 21.2-19 8.8-37.5 18.6-55.5 29.3-11.7 7.8-22.6 16.6-32.7 26.4-8.3 8.7-17.2 16.7-26.6 24.2-9.8 7.2-21.1 12.1-33.1 14-14.7 1.9-29.6-0.4-43.1-6.5-9.7-3.7-18.1-10.2-24-18.8-5-9.2-7.3-19.5-6.8-29.9 0.6-18.3 2.8-36.5 6.6-54.5 2.6-15 5.2-30 6.8-45.1 2.8-27.6 3.1-55.3 1-82.9-0.5-4.6-0.5-9.3 0-13.9 0.6-9.4 8.5-16.6 18-16.5 4.3-0.1 8.6 0.3 12.8 1.1 10 1.2 20 2.9 29.8 5.2 6.1 1.6 12.2 3.8 18.3 5.5 10.2 3 21 3.9 31.6 2.9 11.1-2.6 22.4-4.3 33.8-5.3 4.7 0.2 9.4 1 13.8 2.4 4.6 1.3 8.9 3.6 12.4 6.9 2.5 2.7 4.5 5.8 5.8 9.2 1.9 5.1 3.1 10.4 3.5 15.8 0.2 4.8 0.6 9.6 1.2 14.4 1.7 7.7 5.4 14.9 10.6 20.9 5.3 5.8 11 11.2 17.2 16 5.9 5.2 12.1 10 18.6 14.4 3.1 2.1 6.2 4 9.1 6.3 3 2.2 5.5 5 7.4 8.2 2.4 4.4 3.2 9.5 2 14.4" fill="#F5BD0C"/><path d="M259.4 676.3c4.9-1.9 10.2-2.4 15.4-1.4 5.2 1 10.1 3.1 14.4 6.1 8.3 6.3 15.5 14.1 21.2 22.8 14.1 19.4 27.6 39.2 39.9 59.8 10 16.7 19.1 33.9 30.6 49.6 7.5 10.2 16 19.7 23.6 29.9 7.9 10 13.9 21.4 17.6 33.5 4.4 16.1 2.6 33.2-4.9 48.1-5.4 10.4-13.5 19.1-23.4 25.1-10 6-21.5 9-33.2 8.7-18.4-2.5-36.2-8.1-52.6-16.6-34.9-13.9-72.8-18.3-108.8-29.1-11.1-3.3-21.9-7.3-33.1-10.3-5-1.2-9.9-2.7-14.7-4.7-4.7-2-8.8-5.4-11.5-9.7-2-3.5-3-7.5-2.9-11.5 0.1-4 0.9-7.9 2.3-11.5 2.7-7.5 7.1-14.2 10-21.6 4.4-12.2 6.1-25.3 5-38.2-0.6-12.9-2.9-25.8-3.6-38.7-0.6-5.8-0.4-11.6 0.6-17.3 1.5-11.4 10.4-20.5 21.9-22.2 5.3-0.9 10.6-1.3 15.9-1 5.3 0.3 10.7 0.3 16 0 5.3-0.3 10.6-1.8 15.3-4.3 4.3-2.6 8.1-6.2 11-10.4 2.9-4.2 5.5-8.5 7.9-13 2.4-4.5 5.1-8.7 8.3-12.7 3-4.1 7.1-7.2 11.8-9.4" fill="#F5BD0C"/>`;

const DEFAULT_HEADLESS_WALLPAPER_URL =
  "data:image/svg+xml;utf8," +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 180">
      <rect x="30" y="18" width="260" height="144" rx="22" ry="22" fill="none" stroke="#858d99" stroke-width="6.5" stroke-linecap="round" stroke-linejoin="round"/>
      <path d="M 68 52 L 112 81 L 68 110" fill="none" stroke="#858d99" stroke-width="7" stroke-linecap="round" stroke-linejoin="round"/>
      <path d="M 76 128 H 160" fill="none" stroke="#858d99" stroke-width="7" stroke-linecap="round" stroke-linejoin="round"/>
      <g transform="translate(162, 35) scale(0.106)">${LINUX_TUX_SVG_PATHS}</g>
    </svg>`
  );

function isProfileHeadless(p, st) {
  if (st?.online && typeof st.headless === "boolean") {
    return Boolean(st.headless);
  }
  return Boolean(p?.hostHeadless || st?.headless);
}

function isPortraitWallpaperDimensions(width, height) {
  const w = Number(width);
  const h = Number(height);
  return w > 0 && h > 0 && h > w;
}

function applyWallpaperThumbnailMedia(containerEl, fgImg, bgImg, src, fallbackUrl = DEFAULT_WIN_WALLPAPER_URL) {
  if (!containerEl || !fgImg) return;
  const nextSrc = src || fallbackUrl || DEFAULT_WIN_WALLPAPER_URL;
  const syncLayout = () => {
    const portrait = isPortraitWallpaperDimensions(fgImg.naturalWidth, fgImg.naturalHeight);
    containerEl.classList.toggle("is-portrait", portrait);
    if (bgImg) {
      if (portrait) {
        if (bgImg.getAttribute("src") !== nextSrc) {
          bgImg.src = nextSrc;
        }
      } else if (bgImg.hasAttribute("src")) {
        bgImg.removeAttribute("src");
      }
    }
  };
  fgImg.onload = syncLayout;
  fgImg.onerror = () => {
    containerEl.classList.remove("is-portrait");
    if (bgImg && bgImg.hasAttribute("src")) {
      bgImg.removeAttribute("src");
    }
  };
  if (fgImg.getAttribute("src") !== nextSrc) {
    containerEl.classList.remove("is-portrait");
    if (bgImg && bgImg.hasAttribute("src")) {
      bgImg.removeAttribute("src");
    }
    fgImg.src = nextSrc;
  }
  if (fgImg.complete && fgImg.naturalWidth > 0) {
    syncLayout();
  }
}

let desktopResolutionChipsTemplateHtml = "";
let editorState = {
  hostOS: "",
  isHeadless: false,
  hostScreenWidth: 0,
  hostScreenHeight: 0,
  androidResolutionMode: "auto",
  linuxScaleMode: "proportional",
  sessionProtocol: "RDP",
  transportMode: "P2P_FIRST",
  fullscreen: true,
  width: 0,
  height: 0,
  scalePercent: 0,
  streamFps: 60,
  targetBitrateMbps: 0,
  preferHevc: true,
  rdpPort: 3389,
  streamPort: 34890,
  tunnelAdvOpen: false,
};

const MAX_STREAM_BITRATE_MBPS = 200;

function bitrateMbpsToSliderStep(mbps) {
  const clamped = Math.max(1, Math.min(MAX_STREAM_BITRATE_MBPS, Math.round(Number(mbps) || 1)));
  return Math.round(Math.sqrt((clamped - 1) / (MAX_STREAM_BITRATE_MBPS - 1)) * 1000);
}

function sliderStepToBitrateMbps(step) {
  const f = Math.max(0, Math.min(1, (Number(step) || 0) / 1000));
  return Math.max(1, Math.min(MAX_STREAM_BITRATE_MBPS, Math.round(1 + (MAX_STREAM_BITRATE_MBPS - 1) * f * f)));
}

function normalizeLinuxScaleModeJS(raw) {
  return String(raw || "").trim().toLowerCase() === "fractional" ? "fractional" : "proportional";
}

function syncStreamBitrateControls(mbps) {
  const valEl = document.getElementById("reStreamBitrateValue");
  if (valEl) {
    valEl.textContent = mbps <= 0 ? "自动" : `${mbps} Mbps`;
  }
  document.querySelectorAll("#reStreamBitrateChips .chip").forEach((c) => {
    c.classList.toggle("selected", Number(c.dataset.val) === mbps);
  });
  const sliderEl = document.getElementById("reStreamBitrateSlider");
  if (sliderEl) {
    const step = bitrateMbpsToSliderStep(mbps);
    sliderEl.value = String(step);
    const pct = (step / 10).toFixed(1);
    sliderEl.style.background = `linear-gradient(to right, var(--accent-white) 0%, var(--accent-white) ${pct}%, var(--elevated) ${pct}%, var(--elevated) 100%)`;
  }
}

function showToast(msg, isError = false) {
  const el = document.getElementById("toast");
  if (!el) return;
  el.textContent = msg;
  el.classList.toggle("toast-error", isError);
  el.classList.remove("hidden");
  clearTimeout(toastTimer);
  const timeoutMs = (isError || String(msg).length > 56) ? 9500 : 3400;
  toastTimer = setTimeout(() => el.classList.add("hidden"), timeoutMs);
}

function setDirty(flag) {
  formDirty = flag;
  document.getElementById("dirtyBadge")?.classList.toggle("hidden", !flag);
}

function isRemoteTabActive() {
  return document.getElementById("tab-remote")?.classList.contains("active");
}

function isFilesTabActive() {
  return document.getElementById("tab-files")?.classList.contains("active");
}

function switchTab(tabName) {
  const validTabs = ["remote", "files", "advanced"];
  const mapped = tabName === "devices" ? "remote" : tabName;
  let target = validTabs.includes(mapped) ? mapped : "remote";
  if (target === "files" && typeof fileAvailablePeers !== "undefined" && fileAvailablePeers.length === 0) {
    target = "remote";
  }
  try {
    localStorage.setItem("ldq_active_tab", target);
  } catch {
    // Ignore storage restriction.
  }
  document.querySelectorAll(".nav-btn[data-tab]").forEach((btn) => {
    btn.classList.toggle("active", btn.dataset.tab === target);
  });
  document.querySelectorAll(".tab-panel").forEach((panel) => {
    panel.classList.toggle("active", panel.id === `tab-${target}`);
  });
  if (target !== "remote" && extendOpen) {
    openExtendPopover(false);
  }
  if (target !== "remote" && typeof clearQuickDropHoverAndScroll === "function") {
    clearQuickDropHoverAndScroll();
  }
  if (target === "remote") {
    void refreshSnapshot(false);
    void refreshClientSnapshot();
    void probeRemoteHosts(true);
  } else if (target === "files") {
    void onFilesTabActivated();
  }
}

function formatTimeMs(ms) {
  if (!ms || ms <= 0) return "";
  const d = new Date(ms);
  const pad = (n) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function formatCountdown(sec) {
  const s = Math.max(0, Number(sec) || 0);
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, "0")}:${String(r).padStart(2, "0")}`;
}

let vbCableStatus = null;
let vbCableStatusLoaded = false;
let vbCableLoading = false;

function resolveVbCableState(st) {
  if (!st) return "checking";
  if (st.state) return st.state;
  if (!st.installed) return "not_installed";
  if (st.active) return "ready";
  if (st.disabled) return "disabled";
  return "needs_restart";
}

function resolveVbCableSoundAction(st) {
  const inState = st?.inputState || "";
  const outState = st?.outputState || "";
  if (inState === "disabled") {
    return { target: "playback", label: "打开声音设置" };
  }
  if (outState === "disabled") {
    return { target: "recording", label: "打开声音设置" };
  }
  if (inState === "not_present" || outState === "not_present") {
    return { target: "devmgmt", label: "打开设备管理器" };
  }
  return { target: "playback", label: "打开声音设置" };
}

function renderVbCableStatus(st) {
  const detailEl = document.getElementById("vbCableSettingsDetail");
  const stateTagEl = document.getElementById("vbCableStateTag");
  const openSoundBtn = document.getElementById("openSoundSettingsBtn");
  const installBtn = document.getElementById("installVbCableBtn");
  const refreshBtn = document.getElementById("refreshVbCableBtn");
  if (!detailEl || !installBtn) return;
  if (!st) {
    if (stateTagEl) {
      stateTagEl.textContent = "检测中";
      stateTagEl.className = "tag";
    }
    detailEl.textContent = "检测中...";
    openSoundBtn?.classList.add("hidden");
    installBtn.classList.add("hidden");
    if (refreshBtn) refreshBtn.disabled = false;
    return;
  }
  const state = resolveVbCableState(st);
  if (stateTagEl) {
    if (state === "ready") {
      stateTagEl.textContent = "已就绪";
      stateTagEl.className = "tag tag-success";
    } else if (state === "disabled") {
      stateTagEl.textContent = "已禁用";
      stateTagEl.className = "tag tag-warn";
    } else if (state === "needs_restart") {
      stateTagEl.textContent = "待重启";
      stateTagEl.className = "tag tag-warn";
    } else {
      stateTagEl.textContent = "未安装";
      stateTagEl.className = "tag";
    }
  }
  detailEl.textContent = st.detail || (st.installed ? "已检测到 VB-CABLE 驱动" : "未安装 VB-CABLE（www.vb-cable.com）");
  if (openSoundBtn) {
    if (state === "disabled") {
      const action = resolveVbCableSoundAction(st);
      openSoundBtn.textContent = action.label;
      openSoundBtn.dataset.target = action.target;
      openSoundBtn.classList.remove("hidden");
    } else {
      openSoundBtn.classList.add("hidden");
    }
  }
  if (st.installed) {
    installBtn.classList.add("hidden");
  } else {
    installBtn.classList.remove("hidden");
    installBtn.textContent = st.archiveAvailable ? "安装 VB-CABLE" : "前往官网下载";
  }
  if (refreshBtn) refreshBtn.disabled = false;
}

async function refreshVbCableStatus(showToastOnDone = false) {
  if (vbCableLoading) return vbCableStatus;
  const api = appApi();
  if (!api?.GetVBCableStatus) return null;
  vbCableLoading = true;
  const refreshBtn = document.getElementById("refreshVbCableBtn");
  if (refreshBtn) refreshBtn.disabled = true;
  try {
    const st = await api.GetVBCableStatus();
    vbCableStatus = st;
    vbCableStatusLoaded = true;
    renderVbCableStatus(st);
    if (showToastOnDone) {
      const state = resolveVbCableState(st);
      if (state === "ready") {
        showToast("VB-CABLE 已就绪");
      } else if (state === "disabled") {
        showToast("VB-CABLE 已安装但被禁用，请先启用设备", true);
      } else if (state === "needs_restart") {
        showToast("VB-CABLE 已安装，请重启电脑后重试");
      } else {
        showToast("尚未安装 VB-CABLE");
      }
    }
    return st;
  } catch (err) {
    if (showToastOnDone) {
      showToast(`检测 VB-CABLE 失败：${err?.message || err}`, true);
    }
    return null;
  } finally {
    vbCableLoading = false;
    if (refreshBtn) refreshBtn.disabled = false;
  }
}

async function handleOpenVbCableSoundSettings(btn) {
  const api = appApi();
  if (!api?.OpenWindowsSoundSettings) return;
  const target = btn?.dataset?.target || resolveVbCableSoundAction(vbCableStatus).target;
  try {
    await api.OpenWindowsSoundSettings(target);
  } catch (err) {
    showToast(`打开系统设置失败：${err?.message || err}`, true);
  }
}

function ensureVbCableStatusLoaded() {
  if (vbCableStatusLoaded || vbCableLoading) return;
  void refreshVbCableStatus(false);
}

async function handleInstallVbCableClick(btn) {
  let st = vbCableStatus;
  if (!st) {
    st = await refreshVbCableStatus(false);
    if (!st) return;
  }
  if (st.installed) {
    const state = resolveVbCableState(st);
    if (state === "ready") {
      showToast("VB-CABLE 已就绪，无需重复安装");
    } else if (state === "disabled") {
      showToast("VB-CABLE 已安装但被禁用，请先启用设备", true);
    } else {
      showToast("已检测到 VB-CABLE 驱动，请重启电脑后重试");
    }
    return;
  }
  if (!st.archiveAvailable) {
    const target = st.officialUrl || "https://www.vb-cable.com/";
    if (window.runtime?.BrowserOpenURL) {
      window.runtime.BrowserOpenURL(target);
    } else {
      window.open(target, "_blank", "noopener,noreferrer");
    }
    return;
  }
  const ok = window.confirm(
    "即将安装 VB-CABLE 虚拟麦克风驱动（VB-Audio 捐赠软件，来源 www.vb-cable.com）。\n首次安装可能需要重启电脑后生效，是否继续？"
  );
  if (!ok) return;
  const api = appApi();
  if (!api?.InstallVBCable) return;
  try {
    btn.disabled = true;
    const res = await api.InstallVBCable();
    if (res?.status) {
      vbCableStatus = res.status;
      vbCableStatusLoaded = true;
      renderVbCableStatus(res.status);
    } else {
      await refreshVbCableStatus(false);
    }
    showToast(res?.message || (res?.needsRestart ? "VB-CABLE 已安装，请重启电脑生效" : "VB-CABLE 安装完成"));
  } catch (err) {
    showToast(`安装 VB-CABLE 失败：${err?.message || err}`, true);
    await refreshVbCableStatus(false);
  } finally {
    btn.disabled = false;
  }
}

let macAudioDriverStatus = null;
let macAudioDriverLoaded = false;
let macAudioDriverLoading = false;

function renderMacAudioDriverStatus(st) {
  const detailEl = document.getElementById("macAudioSettingsDetail");
  const stateTagEl = document.getElementById("macAudioStateTag");
  const installBtn = document.getElementById("installMacAudioBtn");
  const uninstallBtn = document.getElementById("uninstallMacAudioBtn");
  const refreshBtn = document.getElementById("refreshMacAudioBtn");
  if (!detailEl || !installBtn) return;
  if (!st) {
    if (stateTagEl) {
      stateTagEl.textContent = "检测中";
      stateTagEl.className = "tag";
    }
    detailEl.textContent = "检测中...";
    installBtn.classList.add("hidden");
    uninstallBtn?.classList.add("hidden");
    if (refreshBtn) refreshBtn.disabled = false;
    return;
  }
  const state = st.state || (st.installed ? (st.active ? "ready" : "not_loaded") : "not_installed");
  if (stateTagEl) {
    if (state === "ready") {
      stateTagEl.textContent = "已就绪";
      stateTagEl.className = "tag tag-success";
    } else if (state === "update_available") {
      stateTagEl.textContent = "可更新";
      stateTagEl.className = "tag tag-warn";
    } else if (state === "not_loaded") {
      stateTagEl.textContent = "待加载";
      stateTagEl.className = "tag tag-warn";
    } else if (state === "blackhole_fallback") {
      stateTagEl.textContent = "BlackHole 兼容";
      stateTagEl.className = "tag tag-success";
    } else {
      stateTagEl.textContent = "未安装";
      stateTagEl.className = "tag";
    }
  }
  detailEl.textContent = st.detail || (st.installed ? "LDQ Remote Microphone 驱动已安装" : "未安装虚拟麦克风驱动");
  if (state === "ready") {
    installBtn.classList.add("hidden");
  } else if (state === "update_available") {
    installBtn.textContent = "更新驱动";
    installBtn.classList.remove("hidden");
  } else if (state === "not_loaded") {
    installBtn.textContent = "重新加载驱动";
    installBtn.classList.remove("hidden");
  } else if (st.bundledAvailable) {
    installBtn.textContent = "安装驱动";
    installBtn.classList.remove("hidden");
  } else {
    installBtn.classList.add("hidden");
  }
  if (uninstallBtn) {
    uninstallBtn.classList.toggle("hidden", !st.installed);
  }
  if (refreshBtn) refreshBtn.disabled = false;
}

async function refreshMacAudioDriverStatus(showToastOnDone = false) {
  if (macAudioDriverLoading) return macAudioDriverStatus;
  const api = appApi();
  if (!api?.GetMacAudioDriverStatus) return null;
  macAudioDriverLoading = true;
  const refreshBtn = document.getElementById("refreshMacAudioBtn");
  if (refreshBtn) refreshBtn.disabled = true;
  try {
    const st = await api.GetMacAudioDriverStatus();
    macAudioDriverStatus = st;
    macAudioDriverLoaded = true;
    renderMacAudioDriverStatus(st);
    if (showToastOnDone) {
      if (st.state === "ready") showToast("LDQ Remote Microphone 驱动已就绪");
      else if (st.state === "update_available") showToast("检测到新版虚拟麦克风驱动，可一键更新");
      else if (st.state === "not_loaded") showToast("驱动已安装但尚未被 CoreAudio 加载，请点击重新加载", true);
      else if (st.state === "blackhole_fallback") showToast("当前检测到 BlackHole 2ch，可一键安装内置独立麦克风驱动");
      else showToast("尚未安装 macOS 虚拟麦克风驱动");
    }
    return st;
  } catch (err) {
    if (showToastOnDone) {
      showToast(`检测虚拟麦克风驱动失败：${err?.message || err}`, true);
    }
    return null;
  } finally {
    macAudioDriverLoading = false;
    if (refreshBtn) refreshBtn.disabled = false;
  }
}

function ensureMacAudioDriverStatusLoaded() {
  if (macAudioDriverLoaded || macAudioDriverLoading) return;
  void refreshMacAudioDriverStatus(false);
}

async function handleInstallMacAudioDriverClick(btn) {
  const api = appApi();
  if (!api?.InstallMacAudioDriver) return;
  const st = macAudioDriverStatus;
  const actionLabel = st?.state === "update_available" ? "更新" : st?.state === "not_loaded" ? "重新加载" : "安装";
  const ok = window.confirm(
    `即将${actionLabel} LDQ Remote Microphone 虚拟麦克风驱动，并短暂重载系统音频服务。\n是否继续？`
  );
  if (!ok) return;
  try {
    btn.disabled = true;
    const res = await api.InstallMacAudioDriver();
    if (res?.status) {
      macAudioDriverStatus = res.status;
      macAudioDriverLoaded = true;
      renderMacAudioDriverStatus(res.status);
    } else {
      await refreshMacAudioDriverStatus(false);
    }
    showToast(res?.message || `虚拟麦克风驱动${actionLabel}完成`);
  } catch (err) {
    showToast(`${actionLabel}虚拟麦克风驱动失败：${err?.message || err}`, true);
    await refreshMacAudioDriverStatus(false);
  } finally {
    btn.disabled = false;
  }
}

async function handleUninstallMacAudioDriverClick(btn) {
  const api = appApi();
  if (!api?.UninstallMacAudioDriver) return;
  const ok = window.confirm(
    "即将卸载 LDQ Remote Audio 虚拟麦克风驱动，并短暂重载系统音频服务。\n卸载后其他设备将无法向本机转发麦克风，是否继续？"
  );
  if (!ok) return;
  try {
    btn.disabled = true;
    const res = await api.UninstallMacAudioDriver();
    if (res?.status) {
      macAudioDriverStatus = res.status;
      macAudioDriverLoaded = true;
      renderMacAudioDriverStatus(res.status);
    } else {
      await refreshMacAudioDriverStatus(false);
    }
    showToast(res?.message || "虚拟麦克风驱动已卸载");
  } catch (err) {
    showToast(`卸载虚拟麦克风驱动失败：${err?.message || err}`, true);
    await refreshMacAudioDriverStatus(false);
  } finally {
    btn.disabled = false;
  }
}

function renderStatusOverview(snap) {
  const verEl = document.getElementById("sidebarAppVersion");
  if (verEl && snap.appVersion) {
    verEl.textContent = snap.appVersion;
  }
  const modeTag = document.getElementById("sidebarModeTag");
  const svcDot = document.getElementById("svcDot");
  const svcTag = document.getElementById("svcStateTag");

  const running = snap.serviceRunning;
  svcDot.className = `dot ${running ? "dot-success" : snap.serviceInstalled ? "dot-danger" : "dot-warn"}`;

  const hostDisplay = snap.hostName || "本机设备";
  const headingEl = document.getElementById("hostTitleHeading");
  if (headingEl) {
    headingEl.textContent = snap.hostName ? `${hostDisplay} · 我的设备` : "我的设备";
  }
  const controlledTag = document.getElementById("hostControlledTag");
  if (controlledTag) {
    controlledTag.classList.toggle("hidden", !snap.remoteControlled);
  }

  if (snap.pipeConnected && snap.hostRunning) {
    modeTag.textContent = "在线";
    modeTag.className = "tag tag-success";
    svcTag.textContent = "运行中";
    svcTag.className = "tag tag-success";
  } else if (running) {
    modeTag.textContent = "兼容模式";
    modeTag.className = "tag tag-warn";
    svcTag.textContent = "运行中";
    svcTag.className = "tag tag-success";
  } else if (snap.serviceInstalled) {
    modeTag.textContent = "已停止";
    modeTag.className = "tag tag-danger";
    svcTag.textContent = "已停止";
    svcTag.className = "tag tag-danger";
  } else {
    modeTag.textContent = "待配置";
    modeTag.className = "tag tag-warn";
    svcTag.textContent = "未安装";
    svcTag.className = "tag tag-warn";
  }

  const startBtn = document.getElementById("svcStartBtn");
  const stopBtn = document.getElementById("svcStopBtn");
  const hostSub = document.getElementById("hostServiceSubline");
  if (hostSub) {
    if (snap.pipeConnected && snap.hostRunning) {
      hostSub.textContent = "被控服务在线，可响应已配对设备接入与文件传输";
    } else if (running) {
      hostSub.textContent = "后台服务运行中，控制管道重连或降级兼容模式下";
    } else if (snap.serviceInstalled) {
      hostSub.textContent = "后台被控服务已停止，点击开启被控即可重新上线";
    } else {
      hostSub.textContent = "后台被控服务未安装，点击开启被控将自动安装并启动";
    }
  }
  renderLocalControlledCard(snap);
  renderLocalTerminalsCard(snap);
  startBtn.disabled = running || !snap.tunnelExeFound;
  startBtn.classList.toggle("hidden", running);
  stopBtn.disabled = !snap.serviceInstalled || !running;
  stopBtn.classList.toggle("hidden", !snap.serviceInstalled || !running);
  document.getElementById("restartHostBtn").disabled = !snap.serviceInstalled;
  const startPairBtn = document.getElementById("startPairingBtn");
  if (startPairBtn) startPairBtn.disabled = !(snap.pipeConnected && snap.hostRunning);
  const hostPairTip = document.getElementById("pairingHostUnavailableTip");
  if (hostPairTip) {
    hostPairTip.classList.toggle("hidden", Boolean(snap.pipeConnected && snap.hostRunning));
  }

  document.getElementById("hostShortFp").textContent = snap.hostShortFingerprint || "未生成";
  document.getElementById("copyHostFpBtn").disabled = !snap.hostFingerprint;

  const localHostOS = normalizeHostOSClient(snap.hostOs);
  const isDarwinHost = localHostOS === "darwin";
  const isLinuxHost = localHostOS === "linux";
  if (isLinuxHost && document.documentElement.dataset.platform !== "linux") {
    document.documentElement.dataset.platform = "linux";
    initLinuxTitlebar();
  }
  const isUnixLocalHost = isDarwinHost || isLinuxHost;
  document.getElementById("uninstallAppBtn")?.classList.toggle("hidden", !isDarwinHost);
  const hideBtn = document.getElementById("hideToTrayBtn");
  if (hideBtn) {
    hideBtn.textContent = isDarwinHost ? "隐藏到菜单栏" : "隐藏到托盘";
    hideBtn.title = isDarwinHost ? "隐藏窗口并在顶部菜单栏常驻" : "隐藏到系统托盘";
  }
  const fileLocalOsTag = document.getElementById("fileLocalOsTag");
  if (fileLocalOsTag) {
    fileLocalOsTag.textContent = isDarwinHost ? "macOS" : isLinuxHost ? "Linux" : "Windows";
  }
  document.getElementById("hostLocalRdpPortField")?.classList.toggle("hidden", isUnixLocalHost);
  document.getElementById("extendHeaderBtn")?.classList.toggle("hidden", isLinuxHost);
  if (isLinuxHost) {
    document.getElementById("extendPopover")?.classList.add("hidden");
  }
  const vddBadge = document.getElementById("metricVddBadge");
  if (vddBadge) {
    const hideBadge = isLinuxHost && !snap.vddInstalled;
    vddBadge.textContent = snap.vddInstalled ? "虚拟屏就绪" : "未安装虚拟屏";
    const tagClass = snap.vddInstalled
      ? "tag tag-success"
      : (isLinuxHost ? "tag tag-warn" : "tag tag-warn tag-clickable");
    vddBadge.className = hideBadge ? `${tagClass} hidden` : tagClass;
    if (isDarwinHost) {
      vddBadge.title = snap.vddDetail || "macOS 原生虚拟显示 (CGVirtualDisplay) 已就绪，无需额外驱动";
    } else if (isLinuxHost) {
      vddBadge.title = snap.vddDetail || "Linux 原生虚拟显示 (Mutter RecordVirtual) 已就绪，支持串流自适应分辨率与缩放（扩展屏暂未支持）";
    } else {
      vddBadge.title = snap.vddInstalled
        ? (snap.vddDetail || "虚拟显示器驱动已就绪")
        : "点击自动安装虚拟显示器驱动";
    }
  }
  document.getElementById("hostVddDivider")?.classList.toggle("hidden", isUnixLocalHost);
  document.getElementById("hostVddRow")?.classList.toggle("hidden", isUnixLocalHost);
  document.getElementById("hostVbCableDivider")?.classList.toggle("hidden", isUnixLocalHost);
  document.getElementById("hostVbCableRow")?.classList.toggle("hidden", isUnixLocalHost);
  if (!isUnixLocalHost) {
    ensureVbCableStatusLoaded();
  }

  const macPerms = snap.macPermissions || null;
  const macBadge = document.getElementById("metricMacPermBadge");
  if (macBadge) {
    macBadge.classList.toggle("hidden", !isDarwinHost);
    if (isDarwinHost && macPerms) {
      const screenOk = Boolean(macPerms.screenRecordingGranted);
      const axOk = Boolean(macPerms.accessibilityGranted);
      if (screenOk && axOk) {
        macBadge.textContent = "控制权限就绪";
        macBadge.className = "tag tag-success";
        macBadge.title = "屏幕录制与辅助功能(键鼠控制)权限均已授予";
      } else {
        macBadge.textContent = !axOk && !screenOk
          ? "需授录屏与辅助功能"
          : !axOk
            ? "待授辅助功能(键鼠)"
            : "待授屏幕录制";
        macBadge.className = "tag tag-warn tag-clickable";
        macBadge.title = "点击请求授权并打开 系统设置 -> 隐私与安全性";
      }
    }
  }
  document.getElementById("hostMacPermDivider")?.classList.toggle("hidden", !isDarwinHost);
  document.getElementById("hostMacPermRow")?.classList.toggle("hidden", !isDarwinHost);
  document.getElementById("hostMacAudioDivider")?.classList.toggle("hidden", !isDarwinHost);
  document.getElementById("hostMacAudioRow")?.classList.toggle("hidden", !isDarwinHost);
  if (isDarwinHost) {
    ensureMacAudioDriverStatusLoaded();
  }
  const macDetailEl = document.getElementById("macPermSettingsDetail");
  const upgDaemonBtn = document.getElementById("upgradeMacDaemonBtn");
  const daemonInstalled = Boolean(macPerms?.systemDaemonInstalled);
  const daemonNeedsRepair = daemonInstalled && Boolean(macPerms?.systemDaemonNeedsRepair);
  if (macDetailEl && isDarwinHost && macPerms) {
    const sText = macPerms.screenRecordingGranted ? "已授权" : "未授权";
    const aText = macPerms.accessibilityGranted ? "已授权" : "未授权（不授权无法响应键鼠点击）";
    const dText = macPerms.fullDiskAccessGranted ? "已授权" : "未授权（远程访问桌面/文稿/全盘文件建议开启）";
    const daemonText = daemonNeedsRepair
      ? "系统级 Daemon（需修复会话代理配置）"
      : daemonInstalled
        ? "系统级 Daemon（未登录可控）"
        : "用户级 LaunchAgent（需登录后可控）";
    const fvText = macPerms.fileVaultEnabled ? " · FileVault 已开启（冷开机需先本地解锁）" : "";
    macDetailEl.textContent = `屏幕录制：${sText} · 辅助功能：${aText} · 完全磁盘访问：${dText} · 服务模式：${daemonText}${fvText}`;
  }
  if (upgDaemonBtn) {
    upgDaemonBtn.classList.toggle("hidden", !isDarwinHost || (daemonInstalled && !daemonNeedsRepair));
    upgDaemonBtn.textContent = daemonNeedsRepair ? "修复系统服务 (需授权)" : "启用未登录可控 (系统服务)";
  }

  const linuxSysInstalled = Boolean(snap.linuxSystemServiceInstalled);
  document.getElementById("hostLinuxServiceDivider")?.classList.toggle("hidden", !isLinuxHost);
  document.getElementById("hostLinuxServiceRow")?.classList.toggle("hidden", !isLinuxHost);
  const linuxSvcDetailEl = document.getElementById("linuxServiceSettingsDetail");
  const upgLinuxBtn = document.getElementById("upgradeLinuxDaemonBtn");
  if (linuxSvcDetailEl && isLinuxHost) {
    if (linuxSysInstalled) {
      linuxSvcDetailEl.textContent = "服务模式：系统级服务（开机未登录与锁屏界面均可控）";
    } else if (snap.serviceInstalled) {
      linuxSvcDetailEl.textContent = "服务模式：用户级服务（需登录后在线，升级后支持开机未登录远控）";
    } else {
      linuxSvcDetailEl.textContent = "服务模式：尚未安装（首次开启将自动引导配置系统级服务）";
    }
  }
  if (upgLinuxBtn) {
    upgLinuxBtn.classList.toggle("hidden", !isLinuxHost || !snap.serviceInstalled || linuxSysInstalled);
  }

  document.getElementById("vddSettingsDetail").textContent = snap.vddInstalled
    ? `已就绪：${snap.vddDetail}`
    : "未安装（串流自适应分辨率与隐私屏需此驱动）";

  document.getElementById("autostartToggle").checked = Boolean(snap.autostartEnabled);
  const autoSub = document.getElementById("autostartSubLabel");
  if (autoSub) {
    autoSub.textContent = isDarwinHost
      ? "登录系统后自动在顶部菜单栏托盘运行（不弹出主窗口）"
      : "开机登录后自动在后台托盘运行（不弹出主窗口）";
  }
  const svcAutoToggle = document.getElementById("serviceAutostartToggle");
  const svcAutoSub = document.getElementById("serviceAutostartSubLabel");
  if (svcAutoToggle) {
    svcAutoToggle.disabled = !snap.serviceInstalled;
    svcAutoToggle.checked = Boolean(snap.serviceAutostart);
  }
  if (svcAutoSub) {
    if (!snap.serviceInstalled) {
      svcAutoSub.textContent = "尚未安装后台服务，点击上方「开启被控」或保存并应用下方配置后即可开启";
    } else if (isDarwinHost) {
      svcAutoSub.textContent = daemonNeedsRepair
        ? "检测到系统级会话代理配置需要修复，请点击上方“修复系统服务 (需授权)”"
        : daemonInstalled
          ? "已开启系统级 Daemon（开机未登录状态也可连接控制，无需打开控制台）"
          : "当前为登录态 LaunchAgent（点击上方“启用未登录可控”可升级为开机即在线）";
    } else if (isLinuxHost) {
      svcAutoSub.textContent = linuxSysInstalled
        ? "已开启系统级服务（开机未登录与锁屏状态均可连接控制，无需打开控制台）"
        : "当前为用户级服务（点击上方“启用未登录可控”可升级为开机即在线）";
    } else {
      svcAutoSub.textContent = "开启后开机自动在后台启动 Windows 服务（未登录锁屏状态也可连接，无需打开控制台）";
    }
  }
  document.getElementById("logPathLabel").textContent = snap.logPath || "";

  const logBox = document.getElementById("logOutput");
  const nextLogText = (snap.recentLogs && snap.recentLogs.length > 0)
    ? snap.recentLogs.join("\n")
    : "暂无服务日志。";
  if (nextLogText !== lastLogRenderText) {
    lastLogRenderText = nextLogText;
    const nearBottom = logBox.scrollHeight - logBox.scrollTop - logBox.clientHeight < 40;
    logBox.textContent = nextLogText;
    if (nearBottom) {
      logBox.scrollTop = logBox.scrollHeight;
    }
  }

  renderClients(snap.authorizedClients || []);
  if (snap.extendDisplay) {
    extendStatus = snap.extendDisplay;
    if (snap.extendDisplay.placement && !snap.extendDisplay.active) {
      // Keep user's selected placement unless host already holds an active placement.
    } else if (snap.extendDisplay.active?.options?.placement) {
      extendPlacement = snap.extendDisplay.active.options.placement;
    }
    renderExtendBadge(snap.extendDisplay);
    if (extendOpen && !isHostRemoteControlled(snap, snap.extendDisplay)) {
      renderExtendPopover();
    }
  }
  if (extendOpen && isHostRemoteControlled(snap, snap.extendDisplay)) {
    openExtendPopover(false);
  }
  syncFileTransferAvailability();
  if (currentClientSnap) {
    renderRemoteClientUI(currentClientSnap);
  }
}

const PC_EXACT_OEM_NAMES = new Set([
  "huawei", "lenovo", "asus", "dell", "hp", "acer", "msi", "gigabyte", "razer", "alienware", "pc", "win",
]);
const PC_PREFIX_HINTS = [
  "desktop-", "laptop-", "win-", "win10-", "win11-", "rog-", "rog ",
];
const PC_SUBSTRING_HINTS = [
  "-pc", "_pc", " pc", "-win", "_win", "workstation", "computer",
  "macbook", "imac", "thinkpad", "surface", "matebook", "magicbook", "legion",
  "电脑", "台式", "笔记本", "主机", "工作站",
];
const TABLET_SUBSTRING_HINTS = ["ipad", "tablet", "matepad", "sm-x", "sm-t", "sm-p", "平板"];

function normalizeDeviceKind(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (s === "pc" || s === "desktop" || s === "windows" || s === "laptop" || s === "computer" || s === "mac") return "pc";
  if (s === "tablet" || s === "pad") return "tablet";
  if (s === "mobile" || s === "phone" || s === "android") return "mobile";
  return "";
}

function hasDelimitedWord(s, word) {
  if (s === word) return true;
  for (const sep of [" ", "-", "_", "/"]) {
    if (s.startsWith(word + sep) || s.endsWith(sep + word) || s.includes(sep + word + sep)) {
      return true;
    }
  }
  return false;
}

function inferDeviceKindFromName(name) {
  const lower = String(name || "").trim().toLowerCase();
  if (!lower) return "mobile";
  if (TABLET_SUBSTRING_HINTS.some((h) => lower.includes(h))) return "tablet";
  if (hasDelimitedWord(lower, "pad") || hasDelimitedWord(lower, "tab")) return "tablet";
  if (PC_EXACT_OEM_NAMES.has(lower)) return "pc";
  if (PC_PREFIX_HINTS.some((p) => lower.startsWith(p))) return "pc";
  if (PC_SUBSTRING_HINTS.some((h) => lower.includes(h))) return "pc";
  if (hasDelimitedWord(lower, "desktop") || hasDelimitedWord(lower, "laptop")) return "pc";
  return "mobile";
}

function resolveClientDeviceKind(item) {
  return (
    normalizeDeviceKind(item?.deviceType) ||
    normalizeDeviceKind(item?.effectiveDeviceType) ||
    inferDeviceKindFromName(item?.name)
  );
}

function deviceSvgIcon(kind = "pc") {
  const norm = normalizeDeviceKind(kind) || "pc";
  if (norm === "mobile") {
    return `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="2" width="14" height="20" rx="2.5"></rect><line x1="12" y1="18" x2="12.01" y2="18"></line></svg>`;
  }
  if (norm === "tablet") {
    return `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2.5"></rect><line x1="17.5" y1="12" x2="17.51" y2="12"></line></svg>`;
  }
  return `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="4" width="20" height="14" rx="2"></rect><line x1="8" y1="21" x2="16" y2="21"></line><line x1="12" y1="18" x2="12" y2="21"></line></svg>`;
}

function computeUnifiedClientMatches(profiles, authorizedClients) {
  const authList = Array.isArray(authorizedClients) ? authorizedClients : [];
  const byFp = new Map();
  const byPeerHostFp = new Map();
  authList.forEach((c) => {
    const fp = normalizeFpHex(c?.fingerprint);
    if (fp.length === 64) {
      byFp.set(fp, c);
    }
    const ph = normalizeFpHex(c?.peerHostFingerprint);
    if (ph.length === 64 && !byPeerHostFp.has(ph)) {
      byPeerHostFp.set(ph, c);
    }
  });

  const matchedByProfileId = new Map();
  const matchedClientFPs = new Set();
  (profiles || []).forEach((p) => {
    if (!p?.id) return;
    let auth = null;
    const peerCli = normalizeFpHex(p.peerClientFingerprint);
    if (peerCli.length === 64 && byFp.has(peerCli)) {
      auth = byFp.get(peerCli);
    }
    if (!auth) {
      const peerHost = normalizeFpHex(p.peerCertFingerprint);
      if (peerHost.length === 64 && byPeerHostFp.has(peerHost)) {
        auth = byPeerHostFp.get(peerHost);
      }
    }
    if (auth) {
      matchedByProfileId.set(p.id, auth);
      matchedClientFPs.add(normalizeFpHex(auth.fingerprint));
    }
  });

  const legacyClients = authList.filter((c) => !matchedClientFPs.has(normalizeFpHex(c?.fingerprint)));
  return { matchedByProfileId, legacyClients };
}

function isProfileControlDenied(p, st, isActiveHost = false) {
  return !isActiveHost && Boolean(st?.online) && Boolean(st?.controlDenied);
}

function isProfileIdleAccessDenied(p, st, isActiveHost = false) {
  return !isActiveHost && Boolean(st?.online) && (Boolean(st?.controlDenied) || Boolean(st?.idleAccessDenied));
}

function isProfileIdleTerminalAllowed(p, st, isActiveHost = false) {
  if (isActiveHost) return true;
  return Boolean(st?.online) && !Boolean(st?.controlDenied) && Boolean(st?.idleTerminalAllowed);
}

function isTerminalSupportedTargetProfile(p, st) {
  const os = String(st?.hostOs || p?.hostOs || "").trim().toLowerCase();
  return !os || os === "windows" || os === "win" || os === "win32" || os === "darwin" || os === "macos" || os === "mac" || os === "linux";
}

function isTerminalWindowOpenForProfile(profileId, snap = currentClientSnap) {
  const list = Array.isArray(snap?.openTerminalProfileIds) ? snap.openTerminalProfileIds : [];
  return Boolean(profileId) && list.includes(profileId);
}

function terminalSvgIcon(size = 15, fill = "currentColor") {
  return `<svg viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="${fill}" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M 5.2 4 H 18.8 A 2.6 2.6 0 0 1 21.4 6.6 V 17.4 A 2.6 2.6 0 0 1 18.8 20 H 5.2 A 2.6 2.6 0 0 1 2.6 17.4 V 6.6 A 2.6 2.6 0 0 1 5.2 4 Z"/><path d="M 7.2 8.8 L 10.8 12.0 L 7.2 15.2"/><path d="M 12.6 15.6 H 16.8"/></svg>`;
}

async function setPeerControlAllowed(fp, allowed, controlEl = null) {
  const api = appApi();
  if (!api || !api.SetClientControlAllowed) return;
  if (controlEl) controlEl.disabled = true;
  try {
    const nextSnap = await api.SetClientControlAllowed(fp, Boolean(allowed));
    currentSnapshot = nextSnap;
    syncFormFromSnapshot(nextSnap);
    renderStatusOverview(nextSnap);
    if (currentClientSnap) {
      lastRemoteHostsRenderKey = null;
      renderRemoteClientUI(currentClientSnap);
    }
    showToast(allowed ? "已允许该设备控制本机" : "已禁止该设备控制本机");
  } catch (err) {
    if (controlEl && "checked" in controlEl) {
      controlEl.checked = !allowed;
    }
    showToast(`权限设置失败：${err?.message || err}`, true);
  } finally {
    if (controlEl) controlEl.disabled = false;
  }
}

async function setPeerIdleAccessAllowed(fp, allowed, controlEl = null) {
  const api = appApi();
  if (!api || !api.SetClientIdleAccessAllowed) return;
  if (controlEl) controlEl.disabled = true;
  try {
    const nextSnap = await api.SetClientIdleAccessAllowed(fp, Boolean(allowed));
    currentSnapshot = nextSnap;
    syncFormFromSnapshot(nextSnap);
    renderStatusOverview(nextSnap);
    if (currentClientSnap) {
      lastRemoteHostsRenderKey = null;
      renderRemoteClientUI(currentClientSnap);
    }
    showToast(
      allowed
        ? "已允许未远控本机时查看文件或转发端口"
        : "已限制仅在远控本机时可查看文件或转发端口"
    );
  } catch (err) {
    if (controlEl && "checked" in controlEl) {
      controlEl.checked = !allowed;
    }
    showToast(`权限设置失败：${err?.message || err}`, true);
  } finally {
    if (controlEl) controlEl.disabled = false;
  }
}

async function setPeerIdleTerminalAllowed(fp, allowed, controlEl = null) {
  const api = appApi();
  if (!api || !api.SetClientIdleTerminalAllowed) return;
  if (controlEl) controlEl.disabled = true;
  try {
    const nextSnap = await api.SetClientIdleTerminalAllowed(fp, Boolean(allowed));
    currentSnapshot = nextSnap;
    syncFormFromSnapshot(nextSnap);
    renderStatusOverview(nextSnap);
    if (currentClientSnap) {
      lastRemoteHostsRenderKey = null;
      renderRemoteClientUI(currentClientSnap);
    }
    showToast(
      allowed
        ? "已允许未远控本机时使用终端"
        : "已限制仅在远控本机时可使用终端"
    );
  } catch (err) {
    if (controlEl && "checked" in controlEl) {
      controlEl.checked = !allowed;
    }
    showToast(`权限设置失败：${err?.message || err}`, true);
  } finally {
    if (controlEl) controlEl.disabled = false;
  }
}

function applyLegacyClientsCollapseUI(hasLegacyClients) {
  const listEl = document.getElementById("clientList");
  const toggleBtn = document.getElementById("toggleLegacyClientsBtn");
  const expanded = Boolean(legacyClientsExpanded && hasLegacyClients);
  if (toggleBtn) {
    toggleBtn.textContent = expanded ? "收起" : "展开";
    toggleBtn.setAttribute("aria-expanded", expanded ? "true" : "false");
  }
  if (listEl) {
    listEl.classList.toggle("hidden", !expanded);
  }
}

function renderClients(clients) {
  const profiles = currentClientSnap?.profiles || [];
  const { legacyClients } = computeUnifiedClientMatches(profiles, clients || []);
  const hasLegacy = legacyClients.length > 0;
  if (!hasLegacy) {
    legacyClientsExpanded = false;
  }
  const renderKey = JSON.stringify(legacyClients);
  const legacyCard = document.getElementById("legacyClientsCard");
  if (renderKey === lastClientsRenderKey) {
    if (legacyCard) legacyCard.classList.toggle("hidden", !hasLegacy);
    applyLegacyClientsCollapseUI(hasLegacy);
    return;
  }
  lastClientsRenderKey = renderKey;
  const countEl = document.getElementById("clientCount");
  if (countEl) countEl.textContent = String(legacyClients.length);
  if (legacyCard) legacyCard.classList.toggle("hidden", !hasLegacy);
  applyLegacyClientsCollapseUI(hasLegacy);
  const listEl = document.getElementById("clientList");
  if (!listEl) return;
  listEl.innerHTML = "";
  if (!hasLegacy) {
    if (currentClientSnap) {
      lastRemoteHostsRenderKey = null;
      renderRemoteClientUI(currentClientSnap);
    }
    return;
  }

  legacyClients.forEach((item) => {
    const row = document.createElement("div");
    row.className = "client-item";

    const leftWrap = document.createElement("div");
    leftWrap.className = "device-card-left";

    const avatar = document.createElement("div");
    avatar.className = "device-avatar";
    avatar.innerHTML = `${deviceSvgIcon(resolveClientDeviceKind(item))}<span class="device-avatar-dot ${item.controlDenied ? "dot-warn" : "dot-success"}"></span>`;
    leftWrap.appendChild(avatar);

    const info = document.createElement("div");
    info.className = "client-info-col";

    const titleRow = document.createElement("div");
    titleRow.className = "client-title-row";

    const nameEl = document.createElement("span");
    nameEl.className = "client-name";
    nameEl.textContent = item.name ? item.name : `已配对设备 (${item.shortFingerprint})`;
    titleRow.appendChild(nameEl);

    const fpTag = document.createElement("span");
    fpTag.className = "tag mono";
    fpTag.title = item.fingerprint;
    fpTag.textContent = item.shortFingerprint;
    titleRow.appendChild(fpTag);

    const meta = document.createElement("div");
    meta.className = "client-meta";

    const timeParts = [];
    if (item.pairedAtMs) {
      timeParts.push(`配对于 ${formatTimeMs(item.pairedAtMs)}`);
    }
    if (item.lastSeenMs) {
      timeParts.push(`最近连接 ${formatTimeMs(item.lastSeenMs)}`);
    }
    if (timeParts.length === 0) {
      timeParts.push(item.source === "static" ? "静态白名单设备" : "旧版单向授权设备");
    }
    const metaText = document.createElement("span");
    metaText.className = "muted";
    metaText.textContent = timeParts.join(" · ");
    meta.appendChild(metaText);

    info.appendChild(titleRow);
    info.appendChild(meta);
    leftWrap.appendChild(info);

    const actions = document.createElement("div");
    actions.className = "btn-row";

    const permBtn = document.createElement("button");
    permBtn.className = `btn btn-xs ${item.controlDenied ? "btn-primary" : "btn-outline"}`;
    permBtn.textContent = item.controlDenied ? "允许控制本机" : "禁止控制本机";
    permBtn.onclick = () => setPeerControlAllowed(item.fingerprint, Boolean(item.controlDenied), permBtn);

    let idlePermBtn = null;
    let idleTermBtn = null;
    if (!item.controlDenied) {
      idlePermBtn = document.createElement("button");
      idlePermBtn.className = `btn btn-xs ${item.idleAccessDenied ? "btn-primary" : "btn-outline"}`;
      idlePermBtn.textContent = item.idleAccessDenied ? "允许未远控文件/端口" : "仅远控时文件/端口";
      idlePermBtn.title = "是否允许未远控本机时查看文件或转发端口";
      idlePermBtn.onclick = () => setPeerIdleAccessAllowed(item.fingerprint, Boolean(item.idleAccessDenied), idlePermBtn);

      idleTermBtn = document.createElement("button");
      idleTermBtn.className = `btn btn-xs ${!item.idleTerminalAllowed ? "btn-primary" : "btn-outline"}`;
      idleTermBtn.textContent = item.idleTerminalAllowed ? "仅远控时终端" : "允许未远控终端";
      idleTermBtn.title = "是否允许未远控本机时使用终端";
      idleTermBtn.onclick = () => setPeerIdleTerminalAllowed(item.fingerprint, !Boolean(item.idleTerminalAllowed), idleTermBtn);
    }

    const renameBtn = document.createElement("button");
    renameBtn.className = "btn btn-xs btn-outline";
    renameBtn.textContent = "编辑";
    renameBtn.onclick = () => openRenameModal(item);

    const rmBtn = document.createElement("button");
    rmBtn.className = "btn btn-xs btn-danger-outline";
    rmBtn.textContent = "解除配对";
    rmBtn.onclick = async () => {
      try {
        rmBtn.disabled = true;
        const nextSnap = await appApi().RemoveClient(item.fingerprint);
        currentSnapshot = nextSnap;
        syncFormFromSnapshot(nextSnap);
        renderStatusOverview(nextSnap);
        showToast(`已解除配对：${item.name || item.shortFingerprint}`);
      } catch (err) {
        showToast(`解除失败：${err?.message || err}`, true);
      } finally {
        rmBtn.disabled = false;
      }
    };

    actions.appendChild(permBtn);
    if (idlePermBtn) {
      actions.appendChild(idlePermBtn);
    }
    if (idleTermBtn) {
      actions.appendChild(idleTermBtn);
    }
    actions.appendChild(renameBtn);
    actions.appendChild(rmBtn);
    row.appendChild(leftWrap);
    row.appendChild(actions);
    listEl.appendChild(row);
  });

  if (currentClientSnap) {
    lastRemoteHostsRenderKey = null;
    renderRemoteClientUI(currentClientSnap);
  }
}

function syncRenameTypeChips() {
  const wrap = document.getElementById("renameDeviceTypeChips");
  if (!wrap) return;
  wrap.querySelectorAll(".chip[data-type]").forEach((btn) => {
    const val = btn.dataset.type || "";
    btn.classList.toggle("selected", val === renameSelectedDeviceType);
  });
}

function openRenameModal(item) {
  renameTargetFp = item.fingerprint;
  renameSelectedDeviceType = normalizeDeviceKind(item.deviceType);
  document.getElementById("renameModalSub").textContent = item.shortFingerprint;
  const inp = document.getElementById("renameModalInput");
  inp.value = item.name || "";
  syncRenameTypeChips();
  document.getElementById("renameModal").classList.remove("hidden");
  setTimeout(() => inp.focus(), 30);
}

function closeRenameModal() {
  renameTargetFp = "";
  renameSelectedDeviceType = "";
  document.getElementById("renameModal").classList.add("hidden");
}

function openQrZoomModal() {
  const modal = document.getElementById("qrZoomModal");
  const src = document.getElementById("pairingQrImg").src;
  if (!modal || !src) return;
  document.getElementById("pairingQrZoomImg").src = src;
  modal.classList.remove("hidden");
}

function closeQrZoomModal() {
  const modal = document.getElementById("qrZoomModal");
  if (modal) modal.classList.add("hidden");
}

function renderPairingPanel(res) {
  const card = document.getElementById("pairingCard");
  const tip = document.getElementById("pairingHostUnavailableTip");
  const st = res?.status;
  if (!card) return;
  const hostReady = Boolean(currentSnapshot?.pipeConnected && currentSnapshot?.hostRunning);
  if (tip) tip.classList.toggle("hidden", hostReady);
  if (!pairingOpen || !st) {
    card.classList.toggle("hidden", !hostReady);
    closeQrZoomModal();
    return;
  }
  card.classList.remove("hidden");
  if (tip) tip.classList.add("hidden");

  const body = document.getElementById("pairingBody");
  const banner = document.getElementById("pairingSuccessBanner");
  const dot = document.getElementById("pairingStatusDot");
  const countdownTag = document.getElementById("pairingCountdownTag");
  const attemptsTag = document.getElementById("pairingAttemptsTag");
  const hint = document.getElementById("pairingHintText");

  if (st.consumed) {
    closeQrZoomModal();
    body.classList.add("hidden");
    banner.classList.remove("hidden");
    dot.className = "dot dot-success";
    countdownTag.textContent = "已绑定";
    countdownTag.className = "tag tag-success";
    document.getElementById("pairingSuccessText").textContent =
      `✅ 已成功配对：${st.pairedDeviceName || st.pairedFingerprint}`;
    stopPairingPolling();
    setTimeout(() => {
      pairingOpen = false;
      if (addDeviceTab === "my-code") {
        document.getElementById("pairRemoteModal")?.classList.add("hidden");
      }
    }, 1500);
    return;
  }

  banner.classList.add("hidden");
  body.classList.remove("hidden");

  const remAttempts = Math.max(0, (st.maxAttempts || 5) - (st.failedAttempts || 0));
  attemptsTag.textContent = `剩余 ${remAttempts}/${st.maxAttempts || 5} 次机会`;

  if (!st.active) {
    closeQrZoomModal();
    dot.className = "dot dot-danger";
    countdownTag.textContent = "已失效";
    countdownTag.className = "tag tag-danger";
    hint.textContent = st.invalidReason || "当前配对码已过期或已作废，请点击「换一组」重新生成";
    document.getElementById("pairingPinDisplay").textContent = "----- -----";
    stopPairingPolling();
    return;
  }

  dot.className = "dot dot-success";
  countdownTag.textContent = formatCountdown(st.remainingSec);
  countdownTag.className = st.remainingSec <= 30 ? "tag tag-warn mono" : "tag tag-success mono";
  hint.textContent = "打开控制端「LDQ远程」→ 点击「配对设备」，扫码或输入右侧配对码即可自动配对";
  const formattedPin = st.formattedPinCode || st.pinCode || "----- -----";
  document.getElementById("pairingPinDisplay").textContent = formattedPin;
  const zoomPin = document.getElementById("qrZoomPin");
  if (zoomPin) zoomPin.textContent = formattedPin;
  if (res.qrDataUrl) {
    document.getElementById("pairingQrImg").src = res.qrDataUrl;
    const zoomImg = document.getElementById("pairingQrZoomImg");
    if (zoomImg) zoomImg.src = res.qrDataUrl;
  }
}

function stopPairingPolling() {
  if (pairingPollTimer) {
    clearInterval(pairingPollTimer);
    pairingPollTimer = null;
  }
}

function startPairingPolling() {
  stopPairingPolling();
  pairingPollTimer = setInterval(async () => {
    if (!pairingOpen) {
      stopPairingPolling();
      return;
    }
    try {
      const res = await appApi().GetPairingStatus();
      renderPairingPanel(res);
      if (res?.snapshot) {
        currentSnapshot = res.snapshot;
        syncFormFromSnapshot(res.snapshot);
        renderStatusOverview(res.snapshot);
        await refreshClientSnapshot();
        void probeRemoteHosts(true);
        showToast(`新设备已配对：${res.status?.pairedDeviceName || ""}`);
      } else if (res?.status?.consumed) {
        await refreshSnapshot(false);
        await refreshClientSnapshot();
        void probeRemoteHosts(true);
      }
    } catch {
      // Ignore transient poll glitches.
    }
  }, 1000);
}

function populateNetworkInterfaces(ifaces, selectedIP) {
  const sel = document.getElementById("cfgBindIP");
  const val = selectedIP || "auto";
  const renderKey = `${val}|${JSON.stringify(ifaces || [])}`;
  if (renderKey === lastNicRenderKey) {
    if (sel.value !== val) {
      sel.value = val;
    }
    return;
  }
  lastNicRenderKey = renderKey;
  sel.innerHTML = "";
  const autoOpt = document.createElement("option");
  autoOpt.value = "auto";
  autoOpt.textContent = "Auto · 自动选择物理网卡";
  sel.appendChild(autoOpt);

  (ifaces || []).forEach((iface) => {
    const opt = document.createElement("option");
    opt.value = iface.ip;
    const famTag = iface.family === "v6" ? "[IPv6] " : "[IPv4] ";
    const suffix = iface.isVirtual ? " [虚拟网卡]" : iface.recommended ? " [推荐]" : "";
    opt.textContent = `${famTag}${iface.ip} · ${iface.name}${suffix}`;
    sel.appendChild(opt);
  });

  if (![...sel.options].some((o) => o.value === val)) {
    const custom = document.createElement("option");
    custom.value = val;
    custom.textContent = `${val} (当前设置)`;
    sel.appendChild(custom);
  }
  sel.value = val;
}

function splitLegacyServerAddrs(raw) {
  return String(raw || "")
    .split(/[,;]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function getRelayUsageNames(idsOrId) {
  const idSet = new Set(
    (Array.isArray(idsOrId) ? idsOrId : [idsOrId])
      .map((x) => String(x || "").trim())
      .filter(Boolean)
  );
  if (idSet.size === 0) return [];
  const names = [];
  if (selectedHostRelayIds.some((id) => idSet.has(id))) {
    names.push("本机被控");
  }
  const profs = currentClientSnap?.profiles || [];
  profs.forEach((p) => {
    if (Array.isArray(p.relayPoolIds) && p.relayPoolIds.some((id) => idSet.has(id))) {
      names.push(p.name || p.tunnelRoom || "未命名设备");
    }
  });
  return names;
}

function getRelayPoolViewApi() {
  return window.LdqRelayPoolView || {
    FREE_P2P_GROUP_ID: "__ldq_free_p2p__",
    FREE_P2P_GROUP_NAME: "LDQ免费P2P节点",
    hasFreeP2PEntries: (pool) => Array.isArray(pool) && pool.some((e) => Boolean(String(e?.presetKey || "").trim())),
    buildDisplayRelayPoolRows: (pool) => (Array.isArray(pool) ? pool.map((e) => ({ ...e, isFreeGroup: false, memberIds: [e.id] })) : []),
    isDisplayRelaySelected: (item, ids) => (Array.isArray(ids) ? ids.includes(item?.id) : false),
    toggleDisplayRelaySelection: (item, ids) => {
      const cur = Array.isArray(ids) ? ids : [];
      return cur.includes(item?.id) ? cur.filter((x) => x !== item?.id) : [...cur, item?.id];
    },
    expandPoolIdsWithFreeGroup: (ids) => (Array.isArray(ids) ? ids : []),
  };
}

function formatCompactPoolAddr(addr) {
  const clean = String(addr || "").trim();
  return clean.replace(/:34880$/, "");
}

function resolveMatchedPoolIDsFromProfile(profile, pool) {
  if (Array.isArray(profile?.relayPoolIds) && profile.relayPoolIds.length > 0) {
    const valid = new Set(pool.map((e) => e.id));
    return profile.relayPoolIds.filter((id) => valid.has(id));
  }
  const addrs = [];
  if (Array.isArray(profile?.relayServers) && profile.relayServers.length > 0) {
    profile.relayServers.forEach((r) => addrs.push(r.addr));
  } else if (profile?.tunnelServer) {
    splitLegacyServerAddrs(profile.tunnelServer).forEach((a) => addrs.push(a));
  }
  const byKey = new Map();
  pool.forEach((e) => {
    byKey.set(formatCompactPoolAddr(e.addr).toLowerCase(), e.id);
    byKey.set(String(e.addr || "").trim().toLowerCase(), e.id);
  });
  const out = [];
  addrs.forEach((a) => {
    const k1 = formatCompactPoolAddr(a).toLowerCase();
    const k2 = String(a || "").trim().toLowerCase();
    const id = byKey.get(k1) || byKey.get(k2);
    if (id && !out.includes(id)) out.push(id);
  });
  return out;
}

function renderRelayChipSelector({ containerId, pool, selectedIds, onSelectionChange, emptyHint }) {
  const box = document.getElementById(containerId);
  if (!box) return;
  box.innerHTML = "";
  const api = getRelayPoolViewApi();
  const displayRows = api.buildDisplayRelayPoolRows(pool);
  if (displayRows.length === 0) {
    const hint = document.createElement("div");
    hint.className = "relay-empty-hint";
    hint.textContent = emptyHint || "中转服务器列表为空，请先在「设置」中添加";
    box.appendChild(hint);
    return;
  }
  displayRows.forEach((item) => {
    const isSel = api.isDisplayRelaySelected(item, selectedIds);
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = `relay-sel-chip${isSel ? " selected" : ""}`;
    btn.onclick = () => onSelectionChange(api.toggleDisplayRelaySelection(item, selectedIds));

    const chk = document.createElement("span");
    chk.className = "relay-sel-check";
    chk.textContent = isSel ? "✓" : "+";

    const nameSpan = document.createElement("span");
    nameSpan.textContent = item.name || "未命名";

    btn.appendChild(chk);
    btn.appendChild(nameSpan);
    box.appendChild(btn);
  });
}

function refreshAllRelaySelectors() {
  renderRelayChipSelector({
    containerId: "hostRelayChips",
    pool: currentRelayPool,
    selectedIds: selectedHostRelayIds,
    emptyHint: "暂未添加全局中转节点，点击上方“+”添加后再勾选本机挂载节点",
    onSelectionChange: (nextIds) => {
      selectedHostRelayIds = nextIds;
      setDirty(true);
      refreshAllRelaySelectors();
    },
  });
  renderRelayChipSelector({
    containerId: "pairRelayChips",
    pool: currentRelayPool,
    selectedIds: selectedPairRelayIds,
    emptyHint: "暂未配置全局中转节点，将仅通过局域网自动发现",
    onSelectionChange: (nextIds) => {
      selectedPairRelayIds = nextIds;
      updatePairServerSummaryHint();
      refreshAllRelaySelectors();
    },
  });
  renderRelayChipSelector({
    containerId: "reRelayChips",
    pool: currentRelayPool,
    selectedIds: selectedReRelayIds,
    emptyHint: "暂无可选节点，请点击右上角「管理中转节点」添加",
    onSelectionChange: (nextIds) => {
      selectedReRelayIds = nextIds;
      refreshAllRelaySelectors();
    },
  });
}

function updatePairServerSummaryHint() {
  const hint = document.getElementById("pairServerSummaryHint");
  if (!hint) return;
  const api = getRelayPoolViewApi();
  const displayRows = api.buildDisplayRelayPoolRows(currentRelayPool);
  const pickedNames = displayRows
    .filter((item) => api.isDisplayRelaySelected(item, selectedPairRelayIds))
    .map((item) => item.name)
    .filter(Boolean);
  const extra = document.getElementById("pairServerInput")?.value?.trim() || "";
  if (pickedNames.length > 0) {
    hint.textContent = extra ? `${pickedNames.join("、")} + 临时` : `已选：${pickedNames.join("、")}`;
  } else if (extra) {
    hint.textContent = extra;
  } else {
    hint.textContent = "仅局域网自动发现";
  }
}

function createRelayPoolManager({ listId, addBtnId, syncBtnId }) {
  let poolRows = [];
  let pendingConfirmDeleteId = "";
  let syncingFreeNodes = false;
  let draggingRelayId = "";
  let reorderInFlight = false;
  let pendingPoolSync = null;

  const isReordering = () => Boolean(draggingRelayId || reorderInFlight);

  const getListEl = () => document.getElementById(listId);

  const updateSyncBtnVisibility = (pool) => {
    const syncBtn = syncBtnId ? document.getElementById(syncBtnId) : null;
    if (!syncBtn) return;
    const hasFree = getRelayPoolViewApi().hasFreeP2PEntries(pool);
    syncBtn.hidden = hasFree;
    syncBtn.style.display = hasFree ? "none" : "";
  };

  const syncFromPool = (pool, force = false) => {
    const clean = Array.isArray(pool) ? pool : [];
    updateSyncBtnVisibility(clean);
    if (isReordering()) {
      pendingPoolSync = clean;
      return;
    }
    if (!force && hasPendingEdits()) return;
    pendingConfirmDeleteId = "";
    const displayRows = getRelayPoolViewApi().buildDisplayRelayPoolRows(clean);
    poolRows = displayRows.map((e) => ({
      id: e.id,
      name: String(e.name || ""),
      addr: e.isFreeGroup ? "" : String(e.addr || ""),
      token: e.isFreeGroup ? "" : String(e.token || ""),
      tokenConfigured: e.isFreeGroup ? false : Boolean(e.tokenConfigured || String(e.token || "").trim() !== ""),
      presetKey: String(e.presetKey || ""),
      p2pOnly: Boolean(e.p2pOnly),
      isFreeGroup: Boolean(e.isFreeGroup),
      memberIds: Array.isArray(e.memberIds) ? [...e.memberIds] : [],
      editing: false,
      draftName: String(e.name || ""),
      draftAddr: e.isFreeGroup ? "" : String(e.addr || ""),
      draftToken: e.isFreeGroup ? "" : String(e.token || ""),
      draftTokenDirty: false,
      busy: false,
    }));
    render();
  };

  const hasPendingEdits = () => poolRows.some((r) => r.editing);

  const render = (focusIdx = -1) => {
    const listEl = getListEl();
    if (!listEl) return;
    listEl.innerHTML = "";
    if (poolRows.length === 0) {
      const hint = document.createElement("div");
      hint.className = "relay-empty-hint";
      hint.textContent = "暂未添加中转节点，点击右上角 + 添加常用节点";
      listEl.appendChild(hint);
      return;
    }

    let nameInputToFocus = null;
    poolRows.forEach((row, idx) => {
      if (row.editing) {
        const wrap = document.createElement("div");
        wrap.className = "relay-edit-row";

        const inputs = document.createElement("div");
        inputs.className = "relay-edit-inputs";

        const nameInp = document.createElement("input");
        nameInp.type = "text";
        nameInp.maxLength = 32;
        nameInp.placeholder = "名称标签（如 广州节点）";
        nameInp.value = row.draftName;
        nameInp.oninput = (ev) => { row.draftName = ev.target.value; };

        const addrInp = document.createElement("input");
        addrInp.type = "text";
        addrInp.className = "mono-small";
        addrInp.placeholder = "地址（如 relay.example.com:34880）";
        addrInp.value = row.draftAddr;
        addrInp.oninput = (ev) => { row.draftAddr = ev.target.value; };

        const tokInp = document.createElement("input");
        tokInp.type = "password";
        tokInp.placeholder = (row.tokenConfigured && !row.draftTokenDirty)
          ? "已设密钥（留空不变）"
          : "服务端密钥（无鉴权留空）";
        tokInp.value = row.draftToken;
        tokInp.oninput = (ev) => {
          row.draftToken = ev.target.value;
          row.draftTokenDirty = true;
          row.tokenConfigured = false;
        };

        const submitRow = async () => {
          if (row.busy) return;
          const cleanName = String(row.draftName || "").trim();
          const cleanAddr = String(row.draftAddr || "").trim();
          if (!cleanName) {
            showToast("请填写中转节点名称标签", true);
            nameInp.focus();
            return;
          }
          if (!cleanAddr) {
            showToast("请填写中转服务器地址", true);
            addrInp.focus();
            return;
          }
          const api = appApi();
          if (!api?.SaveRelayPoolEntry) return;
          row.busy = true;
          okBtn.disabled = true;
          try {
            const res = await api.SaveRelayPoolEntry({
              id: row.id || "",
              name: cleanName,
              addr: cleanAddr,
              token: row.draftToken,
              keepOldToken: !row.draftTokenDirty && Boolean(row.tokenConfigured || row.token),
            });
            row.editing = false;
            currentRelayPool = res.relayPool || [];
            if (res.clientSnapshot) {
              currentClientSnap = res.clientSnapshot;
              renderRemoteClientUI(res.clientSnapshot);
            }
            syncFromPool(currentRelayPool);
            refreshAllRelaySelectors();
            if (res.hostSyncPending) {
              setDirty(true);
              showToast(`已保存「${cleanName}」；该节点正用于本机被控，请点击「保存并应用到服务」同步到服务`);
            } else {
              showToast(`已保存中转节点：${cleanName}`);
            }
          } catch (err) {
            showToast(`保存节点失败：${err?.message || err}`, true);
          } finally {
            row.busy = false;
            okBtn.disabled = false;
          }
        };

        [nameInp, addrInp, tokInp].forEach((inp) => {
          inp.addEventListener("keydown", (ev) => {
            if (ev.key === "Enter") {
              ev.preventDefault();
              void submitRow();
            }
          });
        });

        inputs.appendChild(nameInp);
        inputs.appendChild(addrInp);
        inputs.appendChild(tokInp);

        const actions = document.createElement("div");
        actions.className = "relay-row-actions";

        const okBtn = document.createElement("button");
        okBtn.type = "button";
        okBtn.className = "btn btn-xs btn-primary";
        okBtn.textContent = "确认";
        okBtn.onclick = () => { void submitRow(); };

        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "btn btn-xs btn-danger-outline";
        delBtn.textContent = row.id ? "取消" : "删除";
        delBtn.onclick = () => {
          if (!row.id) {
            poolRows.splice(idx, 1);
            render();
          } else {
            row.editing = false;
            row.draftName = row.name;
            row.draftAddr = row.addr;
            row.draftToken = row.token;
            row.draftTokenDirty = false;
            render();
          }
        };

        actions.appendChild(okBtn);
        actions.appendChild(delBtn);
        wrap.appendChild(inputs);
        wrap.appendChild(actions);
        listEl.appendChild(wrap);
        if (idx === focusIdx) {
          nameInputToFocus = nameInp;
        }
      } else {
        const wrap = document.createElement("div");
        wrap.className = "relay-item-row";
        wrap.dataset.relayId = row.id;

        if (poolRows.length > 1 && !hasPendingEdits()) {
          const handle = document.createElement("span");
          handle.className = "relay-drag-handle";
          handle.title = "按住上下拖动调整顺序";
          handle.innerHTML = `<svg viewBox="0 0 1024 1024" width="14" height="14" aria-hidden="true"><path d="M153.6 237.056a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z m0 307.2a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z m0 307.2a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z" fill="currentColor"></path></svg>`;
          wrap.appendChild(handle);

          wrap.addEventListener("pointerdown", (ev) => {
            if (ev.button !== 0 || hasPendingEdits() || isReordering()) return;
            const t = ev.target;
            if (t && (t.closest("button") || t.closest("input") || t.closest("a"))) return;
            // Prevent WKWebView/WebKitGTK from starting native text selection across rows while dragging.
            ev.preventDefault();
            const startY = ev.clientY;
            const pointerId = ev.pointerId;
            let dragging = false;
            draggingRelayId = row.id;
            const initialIds = Array.from(listEl.querySelectorAll(".relay-item-row[data-relay-id]")).map((el) => el.dataset.relayId || "");
            let lastAnchorY = startY;

            const onSelectStart = (sev) => {
              sev.preventDefault();
            };

            const onMove = (mev) => {
              if (mev.pointerId !== pointerId) return;
              if (!dragging) {
                if (Math.abs(mev.clientY - startY) < 6) return;
                dragging = true;
                pendingConfirmDeleteId = "";
                wrap.classList.add("is-dragging");
                document.body.classList.add("is-reordering-relay-pool");
                try { window.getSelection?.()?.removeAllRanges?.(); } catch (_) {}
                try { wrap.setPointerCapture(pointerId); } catch (_) {}
              }
              mev.preventDefault();
              const dy = mev.clientY - lastAnchorY;
              wrap.style.transform = `translateY(${dy}px)`;

              const siblings = Array.from(listEl.querySelectorAll(".relay-item-row[data-relay-id]"));
              const myIdx = siblings.indexOf(wrap);
              if (myIdx < 0) return;
              const prev = myIdx > 0 ? siblings[myIdx - 1] : null;
              const next = myIdx < siblings.length - 1 ? siblings[myIdx + 1] : null;
              if (prev) {
                const pr = prev.getBoundingClientRect();
                if (mev.clientY < pr.top + pr.height * 0.5) {
                  const oldTop = wrap.getBoundingClientRect().top;
                  listEl.insertBefore(wrap, prev);
                  lastAnchorY += wrap.getBoundingClientRect().top - oldTop;
                  wrap.style.transform = `translateY(${mev.clientY - lastAnchorY}px)`;
                  return;
                }
              }
              if (next) {
                const nr = next.getBoundingClientRect();
                if (mev.clientY > nr.top + nr.height * 0.5) {
                  const oldTop = wrap.getBoundingClientRect().top;
                  listEl.insertBefore(wrap, next.nextSibling);
                  lastAnchorY += wrap.getBoundingClientRect().top - oldTop;
                  wrap.style.transform = `translateY(${mev.clientY - lastAnchorY}px)`;
                }
              }
            };

            const flushDeferredSync = (fallbackRender) => {
              if (pendingPoolSync !== null) {
                const deferred = pendingPoolSync;
                pendingPoolSync = null;
                currentRelayPool = deferred;
                syncFromPool(deferred);
                refreshAllRelaySelectors();
              } else if (fallbackRender) {
                render();
              }
            };

            const finish = async (fev) => {
              if (fev && fev.pointerId !== pointerId) return;
              window.removeEventListener("pointermove", onMove);
              window.removeEventListener("pointerup", finish);
              window.removeEventListener("pointercancel", finish);
              document.removeEventListener("selectstart", onSelectStart);
              document.body.classList.remove("is-reordering-relay-pool");
              const wasDragging = dragging;
              dragging = false;
              wrap.classList.remove("is-dragging");
              wrap.style.transform = "";
              if (wasDragging) {
                try { wrap.releasePointerCapture(pointerId); } catch (_) {}
              }
              if (!wasDragging) {
                draggingRelayId = "";
                flushDeferredSync(false);
                return;
              }
              const nextIds = Array.from(listEl.querySelectorAll(".relay-item-row[data-relay-id]"))
                .map((el) => el.dataset.relayId || "")
                .filter(Boolean);
              const changed = nextIds.length === initialIds.length && nextIds.some((id, i) => id !== initialIds[i]);
              if (!changed) {
                draggingRelayId = "";
                flushDeferredSync(true);
                return;
              }
              const api = appApi();
              if (!api?.ReorderRelayPoolEntries) {
                draggingRelayId = "";
                flushDeferredSync(true);
                return;
              }
              reorderInFlight = true;
              draggingRelayId = "";
              try {
                const res = await api.ReorderRelayPoolEntries(nextIds);
                pendingPoolSync = null;
                reorderInFlight = false;
                currentRelayPool = res.relayPool || [];
                if (res.clientSnapshot) {
                  currentClientSnap = res.clientSnapshot;
                  renderRemoteClientUI(res.clientSnapshot);
                }
                syncFromPool(currentRelayPool);
                refreshAllRelaySelectors();
              } catch (err) {
                reorderInFlight = false;
                showToast(`调整中转节点顺序失败：${err?.message || err}`, true);
                flushDeferredSync(true);
              }
            };

            document.addEventListener("selectstart", onSelectStart);
            window.addEventListener("pointermove", onMove, { passive: false });
            window.addEventListener("pointerup", finish);
            window.addEventListener("pointercancel", finish);
          });
        }

        const infoCol = document.createElement("div");
        infoCol.style.minWidth = "0";
        infoCol.style.flex = "1";

        const info = document.createElement("div");
        info.className = "relay-item-info";

        const nameSpan = document.createElement("span");
        nameSpan.className = "relay-item-name";
        nameSpan.textContent = row.name;

        info.appendChild(nameSpan);
        if (row.isFreeGroup) {
          const freeTag = document.createElement("span");
          freeTag.className = "tag tag-success";
          freeTag.textContent = "官方免费节点";
          info.appendChild(freeTag);
        } else {
          const addrSpan = document.createElement("span");
          addrSpan.className = "relay-item-addr mono-small";
          addrSpan.textContent = row.addr;

          const tokTag = document.createElement("span");
          const hasTok = Boolean((row.token && row.token.trim()) || row.tokenConfigured);
          tokTag.className = `tag ${hasTok ? "tag-success" : ""}`;
          tokTag.textContent = hasTok ? "已设密钥" : "无密钥";

          info.appendChild(addrSpan);
          info.appendChild(tokTag);
        }
        if (row.p2pOnly) {
          const p2pTag = document.createElement("span");
          p2pTag.className = "tag";
          p2pTag.textContent = "仅P2P";
          info.appendChild(p2pTag);
        }
        infoCol.appendChild(info);

        const isConfirming = pendingConfirmDeleteId === row.id;
        if (isConfirming) {
          const usages = getRelayUsageNames(row.isFreeGroup ? row.memberIds : row.id);
          const warn = document.createElement("div");
          warn.className = "relay-warn-inline";
          warn.textContent = usages.length > 0
            ? `正被「${usages.join("、")}」使用；再次点击确认将删除并解除关联`
            : row.isFreeGroup
              ? "再次点击「确认删除」移除全部 LDQ免费P2P节点"
              : "再次点击「确认删除」移除此节点";
          infoCol.appendChild(warn);
        }

        const actions = document.createElement("div");
        actions.className = "relay-row-actions";

        if (!row.isFreeGroup) {
          const editBtn = document.createElement("button");
          editBtn.type = "button";
          editBtn.className = "btn btn-xs btn-outline";
          editBtn.textContent = "编辑";
          editBtn.onclick = () => {
            pendingConfirmDeleteId = "";
            row.editing = true;
            row.draftName = row.name;
            row.draftAddr = row.addr;
            row.draftToken = row.token;
            row.draftTokenDirty = false;
            render(idx);
          };
          actions.appendChild(editBtn);
        }

        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "btn btn-xs btn-danger-outline";
        delBtn.textContent = isConfirming ? "确认删除" : "删除";
        delBtn.onclick = async () => {
          if (pendingConfirmDeleteId !== row.id) {
            pendingConfirmDeleteId = row.id;
            render();
            return;
          }
          const api = appApi();
          if (!api?.DeleteRelayPoolEntry) return;
          delBtn.disabled = true;
          try {
            const res = await api.DeleteRelayPoolEntry(row.id);
            pendingConfirmDeleteId = "";
            currentRelayPool = res.relayPool || [];
            const removedSet = new Set(row.isFreeGroup ? row.memberIds : [row.id]);
            selectedHostRelayIds = selectedHostRelayIds.filter((x) => !removedSet.has(x));
            selectedPairRelayIds = selectedPairRelayIds.filter((x) => !removedSet.has(x));
            selectedReRelayIds = selectedReRelayIds.filter((x) => !removedSet.has(x));
            if (res.clientSnapshot) {
              currentClientSnap = res.clientSnapshot;
              renderRemoteClientUI(res.clientSnapshot);
            }
            syncFromPool(currentRelayPool);
            refreshAllRelaySelectors();
            if (res.hostSyncPending) {
              setDirty(true);
              showToast("已删除节点；请点击「保存并应用到服务」同步本机被控配置");
            } else {
              showToast(`已删除中转节点：${row.name}`);
            }
          } catch (err) {
            showToast(`删除节点失败：${err?.message || err}`, true);
          } finally {
            delBtn.disabled = false;
          }
        };

        actions.appendChild(delBtn);
        wrap.appendChild(infoCol);
        wrap.appendChild(actions);
        listEl.appendChild(wrap);
      }
    });

    if (nameInputToFocus) {
      setTimeout(() => nameInputToFocus.focus(), 10);
    }
  };

  const addDraftRow = () => {
    pendingConfirmDeleteId = "";
    poolRows.push({
      id: "",
      name: "",
      addr: "",
      token: "",
      tokenConfigured: false,
      presetKey: "",
      p2pOnly: false,
      editing: true,
      draftName: "",
      draftAddr: "",
      draftToken: "",
      draftTokenDirty: false,
      busy: false,
    });
    render(poolRows.length - 1);
  };

  const syncFreeNodes = async () => {
    if (syncingFreeNodes) return;
    const api = appApi();
    if (!api?.SyncFreeP2PNodes) return;
    const syncBtn = syncBtnId ? document.getElementById(syncBtnId) : null;
    syncingFreeNodes = true;
    if (syncBtn) {
      syncBtn.disabled = true;
      syncBtn.textContent = "添加中...";
    }
    try {
      const res = await api.SyncFreeP2PNodes();
      currentRelayPool = res.relayPool || [];
      if (Array.isArray(res.hostRelayPoolIds)) {
        selectedHostRelayIds = [...res.hostRelayPoolIds];
      }
      if (Array.isArray(res.defaultPairRelayIds)) {
        selectedPairRelayIds = [...res.defaultPairRelayIds];
      }
      if (res.clientSnapshot) {
        currentClientSnap = res.clientSnapshot;
        renderRemoteClientUI(res.clientSnapshot);
      }
      syncFromPool(currentRelayPool, true);
      refreshAllRelaySelectors();
      if (res.hostSyncPending) {
        setDirty(true);
      }
      showToast(res.message || "已添加 LDQ 免费 P2P 节点");
    } catch (err) {
      showToast(`添加失败：${err?.message || err}`, true);
    } finally {
      syncingFreeNodes = false;
      if (syncBtn) {
        syncBtn.disabled = false;
        syncBtn.textContent = "添加LDQ免费P2P节点";
      }
      updateSyncBtnVisibility(currentRelayPool);
    }
  };

  const wire = () => {
    const addBtn = document.getElementById(addBtnId);
    if (addBtn) {
      addBtn.onclick = addDraftRow;
    }
    const syncBtn = syncBtnId ? document.getElementById(syncBtnId) : null;
    if (syncBtn) {
      syncBtn.onclick = () => { void syncFreeNodes(); };
    }
    updateSyncBtnVisibility(currentRelayPool);
  };

  return { wire, syncFromPool, hasPendingEdits, isReordering, addDraftRow };
}

const relayPoolEditor = createRelayPoolManager({
  listId: "relayPoolList",
  addBtnId: "poolAddBtn",
  syncBtnId: "poolSyncFreeP2PBtn",
});

function syncFormFromSnapshot(snap) {
  const cfg = snap.config || {};
  document.getElementById("cfgRoom").value = cfg.room || "";
  const tokInp = document.getElementById("cfgToken");
  tokInp.value = cfg.token || "";
  tokInp.placeholder = (snap.secretsRedacted && snap.tokenConfigured && !cfg.token)
    ? "已配置，留空保持不变"
    : "自动配对同步，建议 16 位以上";
  if (Array.isArray(snap.relayPool)) {
    currentRelayPool = snap.relayPool;
    relayPoolEditor.syncFromPool(currentRelayPool);
  }
  selectedHostRelayIds = Array.isArray(snap.hostRelayPoolIds) ? [...snap.hostRelayPoolIds] : [];
  if (selectedPairRelayIds.length === 0 && Array.isArray(snap.defaultPairRelayIds)) {
    selectedPairRelayIds = [...snap.defaultPairRelayIds];
  }
  refreshAllRelaySelectors();
  populateNetworkInterfaces(snap.networkInterfaces, cfg.bindIP || "auto");
  document.getElementById("cfgStateDir").value = cfg.stateDir || snap.stateDir || "";
  document.getElementById("cfgTargetAddr").value = cfg.targetAddr || "127.0.0.1:3389";
  document.getElementById("cfgStreamTargetAddr").value = cfg.streamTargetAddr || "127.0.0.1:34890";
  document.getElementById("cfgDelayedAutoStart").checked = Boolean(cfg.delayedAutoStart);
  const ovEl = document.getElementById("cfgOverlayDiscovery");
  if (ovEl) ovEl.checked = !Boolean(cfg.disableOverlayDiscovery);
  setDirty(Boolean(snap.hostSyncPending));
}

function collectConfigFromForm() {
  const expandedHostIds = getRelayPoolViewApi().expandPoolIdsWithFreeGroup(selectedHostRelayIds, currentRelayPool);
  if (expandedHostIds.length === 0) {
    showToast("请至少在本机被控配置中勾选一个中转节点", true);
    return null;
  }
  selectedHostRelayIds = expandedHostIds;
  const base = currentSnapshot?.config || {};
  const byId = new Map(currentRelayPool.map((e) => [e.id, e]));
  const picked = expandedHostIds
    .map((id) => byId.get(id))
    .filter(Boolean)
    .map((e) => ({
      name: e.name || "",
      addr: e.addr,
      token: e.token || "",
      tokenConfigured: Boolean(e.tokenConfigured && !String(e.token || "").trim()),
      presetKey: e.presetKey || "",
      p2pOnly: Boolean(e.p2pOnly),
    }));
  const toks = picked.map((e) => e.token || "");
  const uniformTok = picked.length > 0 && toks.every((t) => t === toks[0]) ? toks[0] : "";
  return {
    ...base,
    serverAddr: picked.map((e) => e.addr).join(","),
    relayServers: picked,
    room: document.getElementById("cfgRoom").value.trim(),
    token: document.getElementById("cfgToken").value,
    serverToken: uniformTok,
    bindIP: document.getElementById("cfgBindIP").value || "auto",
    stateDir: document.getElementById("cfgStateDir").value.trim(),
    targetAddr: document.getElementById("cfgTargetAddr").value.trim() || "127.0.0.1:3389",
    streamTargetAddr: document.getElementById("cfgStreamTargetAddr").value.trim() || "127.0.0.1:34890",
    useUPnP: true,
    disableAutoStreamer: false,
    delayedAutoStart: document.getElementById("cfgDelayedAutoStart").checked,
    disableOverlayDiscovery: !(document.getElementById("cfgOverlayDiscovery")?.checked ?? true),
    strictMTLS: true,
    autoPinClients: false,
  };
}

async function applySettings(btn) {
  const api = appApi();
  if (!api) return;
  const cfgPayload = collectConfigFromForm();
  if (!cfgPayload) return;
  try {
    btn.disabled = true;
    const res = api.ApplyServiceConfigWithPool
      ? await api.ApplyServiceConfigWithPool(cfgPayload, selectedHostRelayIds)
      : await api.ApplyConfig(cfgPayload);
    currentSnapshot = res.snapshot;
    syncFormFromSnapshot(res.snapshot);
    renderStatusOverview(res.snapshot);
    showToast(res.message || "已应用到后台服务");
  } catch (err) {
    showToast(`应用失败：${err?.message || err}`, true);
  } finally {
    btn.disabled = false;
  }
}

async function refreshSnapshot(forceFull = false) {
  const api = appApi();
  if (!api) return;
  try {
    const snap = forceFull ? await api.RefreshDashboardFull() : await api.GetDashboard();
    const firstLoad = !currentSnapshot;
    currentSnapshot = snap;
    if (Array.isArray(snap.relayPool) && !relayPoolEditor.hasPendingEdits() && !relayPoolEditor.isReordering()) {
      currentRelayPool = snap.relayPool;
      relayPoolEditor.syncFromPool(currentRelayPool);
    }
    if (firstLoad || (!formDirty && !relayPoolEditor.hasPendingEdits() && !relayPoolEditor.isReordering())) {
      syncFormFromSnapshot(snap);
    } else if (!relayPoolEditor.isReordering()) {
      refreshAllRelaySelectors();
    }
    renderStatusOverview(snap);
    const hasUnpairedNotice = Array.isArray(snap.peerUnpairedNames) && snap.peerUnpairedNames.length > 0;
    if (snap.bidirectionalPaired || hasUnpairedNotice) {
      await refreshClientSnapshot();
    }
    if (hasUnpairedNotice) {
      if (detailCardProfileId && !findRemoteProfileById(detailCardProfileId)) {
        closeDeviceDetailCardModal();
      }
      if (editingRemoteProfileId && !findRemoteProfileById(editingRemoteProfileId)) {
        closeRemoteEditorModal();
      }
      showToast(`对方已解除配对，已自动移除：${snap.peerUnpairedNames.join("、")}`);
    }
    if (snap.bidirectionalPaired) {
      void probeRemoteHosts(true);
    }
  } catch (err) {
    if (!currentSnapshot) {
      showToast(`读取状态失败：${err?.message || err}`, true);
    }
  }
}

async function triggerStartPairing(btn = null) {
  const api = appApi();
  if (!api) return;
  try {
    if (btn) btn.disabled = true;
    const res = await api.StartPairing();
    pairingOpen = true;
    renderPairingPanel(res);
    startPairingPolling();
  } catch (err) {
    showToast(`开启配对失败：${err?.message || err}`, true);
  } finally {
    if (btn) btn.disabled = false;
  }
}

function wireEvents() {
  document.querySelectorAll(".nav-btn[data-tab]").forEach((btn) => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab));
  });
  wireExtendEvents();
  wireUpdateEvents();
  wireFileTransferEvents();
  wireThemeEvents();
  wireFontEvents();
  window.LdqPrivacySettings?.installPrivacySettingsController?.({
    appApi,
    showToast,
    modalBackdrop: window.LdqModalBackdrop,
  })?.wire();
  wireEditContextMenu();

  const formIds = [
    "cfgRoom", "cfgToken", "cfgBindIP",
    "cfgTargetAddr", "cfgStreamTargetAddr", "cfgDelayedAutoStart", "cfgOverlayDiscovery",
  ];
  relayPoolEditor.wire();
  formIds.forEach((id) => {
    const el = document.getElementById(id);
    if (el) {
      el.addEventListener("input", () => setDirty(true));
      el.addEventListener("change", () => setDirty(true));
    }
  });

  document.getElementById("hideToTrayBtn").onclick = () => appApi().HideToTray();

  document.getElementById("refreshPairingBtn")?.addEventListener("click", (e) => triggerStartPairing(e.currentTarget));
  document.getElementById("pairMyCodeCloseBtn")?.addEventListener("click", closePairRemoteModal);
  document.getElementById("copyPinBtn").onclick = async () => {
    const pin = document.getElementById("pairingPinDisplay").textContent.replace(/\s+/g, "");
    if (!pin || !/[0-9A-Za-z]/.test(pin)) return;
    await appApi().CopyText(pin);
    showToast("已复制配对码");
  };
  document.getElementById("pairingQrBtn").onclick = openQrZoomModal;
  document.getElementById("zoomQrBtn").onclick = openQrZoomModal;
  document.getElementById("qrZoomCloseBtn").onclick = closeQrZoomModal;
  bindModalBackdropDismiss("qrZoomModal", closeQrZoomModal);
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") {
      closeQrZoomModal();
    }
  });

  document.getElementById("renameDeviceTypeChips")?.addEventListener("click", (ev) => {
    const btn = ev.target.closest(".chip[data-type]");
    if (!btn) return;
    renameSelectedDeviceType = btn.dataset.type || "";
    syncRenameTypeChips();
  });

  document.getElementById("renameCancelBtn").onclick = closeRenameModal;
  document.getElementById("renameConfirmBtn").onclick = async () => {
    const newName = document.getElementById("renameModalInput").value.trim();
    if (!renameTargetFp || !newName) {
      showToast("请输入设备名称", true);
      return;
    }
    try {
      const api = appApi();
      const snap = typeof api.UpdateClientMeta === "function"
        ? await api.UpdateClientMeta(renameTargetFp, newName, renameSelectedDeviceType)
        : await api.RenameClient(renameTargetFp, newName);
      currentSnapshot = snap;
      syncFormFromSnapshot(snap);
      renderStatusOverview(snap);
      closeRenameModal();
      showToast(`已保存设备设置：${newName}`);
    } catch (err) {
      showToast(`保存失败：${err?.message || err}`, true);
    }
  };
  document.getElementById("renameModalInput").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      document.getElementById("renameConfirmBtn").click();
    } else if (ev.key === "Escape") {
      closeRenameModal();
    }
  });

  document.getElementById("copyHostFpBtn").onclick = async () => {
    if (!currentSnapshot?.hostFingerprint) return;
    await appApi().CopyText(currentSnapshot.hostFingerprint);
    showToast("已复制主机证书指纹");
  };

  document.getElementById("toggleTokenBtn").onclick = (e) => {
    const inp = document.getElementById("cfgToken");
    const show = inp.type === "password";
    inp.type = show ? "text" : "password";
    e.currentTarget.textContent = show ? "隐藏" : "显示";
  };

  document.getElementById("genTokenBtn").onclick = async () => {
    const tok = await appApi().GenerateRandomToken();
    const inp = document.getElementById("cfgToken");
    inp.type = "text";
    document.getElementById("toggleTokenBtn").textContent = "隐藏";
    inp.value = tok;
    setDirty(true);
  };

  document.getElementById("resetCfgBtn").onclick = () => {
    if (currentSnapshot) {
      syncFormFromSnapshot(currentSnapshot);
      showToast("已还原为服务当前配置");
    }
  };

  document.getElementById("applyCfgBtn").onclick = (e) => applySettings(e.currentTarget);

  document.getElementById("restartHostBtn").onclick = async (e) => {
    const btn = e.currentTarget;
    try {
      btn.disabled = true;
      const snap = await appApi().ControlService("restart_host");
      currentSnapshot = snap;
      renderStatusOverview(snap);
      showToast("已触发后台服务重载");
    } catch (err) {
      showToast(`重载失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  };

  document.getElementById("svcStartBtn").onclick = async (e) => {
    const btn = e.currentTarget;
    const wasInstalled = Boolean(currentSnapshot?.serviceInstalled);
    try {
      btn.disabled = true;
      if (!wasInstalled && selectedHostRelayIds.length > 0) {
        const tokInp = document.getElementById("cfgToken");
        if (tokInp && !tokInp.value.trim() && !currentSnapshot?.tokenConfigured && appApi()?.GenerateRandomToken) {
          tokInp.value = await appApi().GenerateRandomToken();
        }
        await applySettings(btn);
        return;
      }
      const snap = await appApi().ControlService("start");
      currentSnapshot = snap;
      if (Array.isArray(snap.relayPool) && !relayPoolEditor.hasPendingEdits() && !relayPoolEditor.isReordering()) {
        currentRelayPool = snap.relayPool;
        relayPoolEditor.syncFromPool(currentRelayPool);
      }
      if (!wasInstalled || (!formDirty && !relayPoolEditor.hasPendingEdits() && !relayPoolEditor.isReordering())) {
        syncFormFromSnapshot(snap);
      }
      renderStatusOverview(snap);
      showToast(wasInstalled ? "后台服务已启动" : "已自动配置并启动后台服务");
    } catch (err) {
      showToast(`启动失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  };

  async function executeStopService() {
    const btn = document.getElementById("svcStopBtn");
    if (!btn || stopServiceInFlight) return;
    stopServiceInFlight = true;
    btn.disabled = true;
    try {
      const snap = await appApi().ControlService("stop");
      currentSnapshot = snap;
      renderStatusOverview(snap);
      showToast("后台服务已停止");
    } catch (err) {
      showToast(`停止失败：${err?.message || err}`, true);
    } finally {
      stopServiceInFlight = false;
      btn.disabled = false;
    }
  }

  document.getElementById("svcStopBtn").onclick = (e) => {
    const btn = e.currentTarget;
    if (!btn || btn.disabled || stopServiceInFlight) return;
    openStopServiceConfirmModal(executeStopService);
  };

  document.getElementById("stopServiceCancelBtn")?.addEventListener("click", closeStopServiceConfirmModal);
  document.getElementById("stopServiceProceedBtn")?.addEventListener("click", () => {
    const fn = pendingStopServiceConfirmFn;
    closeStopServiceConfirmModal();
    if (fn) void fn();
  });
  bindModalBackdropDismiss("stopServiceConfirmModal", closeStopServiceConfirmModal);

  function isVddRebootMessage(msg) {
    const lower = String(msg || "").toLowerCase();
    return (
      lower.includes("需要重启") ||
      lower.includes("重启电脑") ||
      lower.includes("reboot is required") ||
      lower.includes("no reboot pending") ||
      lower.includes("reboot pending") ||
      lower.includes("needrestart") ||
      lower.includes(" 3010") ||
      lower.includes("(3010")
    );
  }

  function buildVddGuideData(errMsg) {
    const svcExe = (currentSnapshot?.tunnelExePath || "ldq-remote-service.exe").replace(/"/g, "");
    const arch = String(currentSnapshot?.hostArch || "").toLowerCase();
    const lower = String(errMsg || "").toLowerCase();
    const isRebootErr = isVddRebootMessage(errMsg);
    const isSigErr =
      lower.includes("0xe0000243") ||
      lower.includes("3758096963") ||
      lower.includes("0x800b0109") ||
      lower.includes("强制签名") ||
      lower.includes("not established as trusted") ||
      lower.includes("code integrity") ||
      lower.includes("authenticode");
    const isPermErr =
      lower.includes("管理员") ||
      lower.includes("拒绝") ||
      lower.includes("access is denied") ||
      lower.includes("privilege");
    const isArm64 = arch === "arm64" || isSigErr || lower.includes("mttvdd") || lower.includes("arm64");

    let subtitle = "请参考下方完整步骤完成系统准备后点击「重试安装」。";
    if (isRebootErr) {
      subtitle = "虚拟显示器驱动或设备节点变更已写入系统，Windows 要求重启电脑完成设备初始化（Windows AMD64 使用官方签名，无需开启测试模式）。";
    } else if (isSigErr) {
      subtitle = "Windows 11 ARM64 默认开启驱动强制签名，拦截了开源 MttVDD 入库（0xE0000243）；按下方步骤临时放行并入库后即可恢复正常启动长期使用。";
    } else if (isPermErr) {
      subtitle = "安装虚拟显示驱动需要管理员权限写入系统 DriverStore、证书存储与设备树。";
    } else if (isArm64) {
      subtitle = "若为全新 ARM64 系统首次安装开源 MttVDD，可能需要先临时开启测试签名模式或通过 F7 禁用强制签名后完成驱动入库。";
    }

    const prepCmds = [
      'reg add "HKLM\\SYSTEM\\CurrentControlSet\\Control\\DeviceGuard\\Scenarios\\HypervisorEnforcedCodeIntegrity" /v "Enabled" /t REG_DWORD /d 0 /f',
      'reg add "HKLM\\SYSTEM\\CurrentControlSet\\Control\\CI\\Config" /v "VulnerableDriverBlocklistEnable" /t REG_DWORD /d 0 /f',
      "bcdedit /set nointegritychecks on",
      "bcdedit /set testsigning on",
      "shutdown /r /t 0",
    ].join("\r\n");
    const installCmd = svcExe.includes(" ") ? `& "${svcExe}" vdd install` : `${svcExe} vdd install`;
    const restoreCmds = ["bcdedit /set testsigning off", "shutdown /r /t 0"].join("\r\n");

    const sections = {
      reboot: [
        {
          title: "第 1 步：保存当前工作并重启一次 Windows",
          desc: "当系统刚卸载过旧版虚拟屏或显示适配器驱动尚未释放时，Windows 会锁住同一设备直到重启完成后重新挂载。",
          cmd: "shutdown /r /t 5",
          copyLabel: "复制重启命令",
        },
        {
          title: "第 2 步：重启回桌面后确认虚拟屏状态",
          desc: "重启上线后打开 LDQ远程，多数情况下虚拟屏已自动变为「虚拟屏就绪」；若仍提示未就绪，再点击一次「安装 / 修复驱动」即可。",
        },
      ],
      testsigning: [
        {
          title: "第 1 步：开启测试签名并放行策略（管理员 PowerShell，会立即重启）",
          desc: "在被控机以管理员身份打开 PowerShell（或 SSH 终端）粘贴运行以下全部命令。\n说明：前 3 条用于关闭内存完整性/拦截列表及引导完整性校验；若提示「该值受安全引导策略保护」，说明设备开启了 Secure Boot，请切到上方「方式二：启动设置 F7」。",
          cmd: prepCmds,
          copyLabel: "复制第 1 步命令",
        },
        {
          title: "第 2 步：重启回桌面后执行驱动安装",
          desc: "电脑重启上线后（SSH 与后台服务会自动启动），点本弹窗右下角「重试安装」（或高级设置里的「安装 / 修复驱动」），也可运行下方命令；程序会自动导入发布者证书并绑定唯一虚拟屏。",
          cmd: installCmd,
          copyLabel: "复制安装命令",
        },
        {
          title: "第 3 步：关闭测试模式水印并第 2 次重启",
          desc: "确认界面已显示「虚拟屏就绪」后运行下方命令恢复日常无水印模式。驱动已写入系统 DriverStore，正常重启后可长期加载（卸载设备时请勿勾选“删除此设备的驱动程序软件”）。",
          cmd: restoreCmds,
          copyLabel: "复制恢复命令",
        },
      ],
      f7: [
        {
          title: "第 1 步：关闭 Windows 安全中心的“内存完整性”",
          desc: "打开系统「设置 → 隐私和安全性 → Windows 安全中心 → 设备安全性 → 内核隔离」，若「内存完整性」处于开启状态请先关闭，并按系统提示重启一次使其生效；原本关闭可跳过此步。",
        },
        {
          title: "第 2 步：重启进入启动设置并按 F7（仅 1 次重启）",
          desc: "按住键盘 Shift 键点击开始菜单「重启」→ 依次选择「疑难解答」→「高级选项」→「启动设置」→「重启」→ 出现蓝屏选项菜单后按数字 7 或 F7 选择「禁用驱动程序强制签名」。\n提示：云主机若无 VNC/显示器画面无法在此界面盲按，请改用「方式一」。",
        },
        {
          title: "第 3 步：进入桌面后完成安装并正常重启恢复",
          desc: "进入桌面后打开 ldq-remote 点击「重试安装」（或高级设置里的「安装 / 修复驱动」）即可成功写入 DriverStore；之后再正常重启一次系统即自动恢复正常签名校验，虚拟屏可长期使用。",
        },
      ],
      general: [
        {
          title: "1. 使用管理员身份运行并确认杀软未拦截",
          desc: "右键 ldq-remote.exe 选择「以管理员身份运行」；请确保 Windows Defender 或其他安全软件未拦截目录内的程序与驱动组件（AMD64 需要 vdd\\nefconw.exe 与 vdd\\driver\\mm.inf，ARM64 已内置 MttVDD）。",
        },
        {
          title: "2. 在管理员终端手动执行并查看完整输出",
          desc: "如需在控制台直观看完整安装日志，可以管理员身份运行以下命令排查具体报错原因：",
          cmd: installCmd,
          copyLabel: "复制安装命令",
        },
      ],
    };

    const allowedTabs = isRebootErr
      ? ["reboot", "general"]
      : isArm64
        ? ["testsigning", "f7", "general"]
        : ["general"];
    const defaultTab = isRebootErr
      ? "reboot"
      : !isArm64
        ? "general"
        : isPermErr && !isSigErr
          ? "general"
          : "testsigning";
    return {
      title: isRebootErr
        ? "虚拟显示器驱动需要重启生效"
        : isArm64
          ? "ARM64 虚拟显示器驱动安装指引"
          : "虚拟显示器驱动安装失败指引",
      subtitle,
      allowedTabs,
      defaultTab,
      sections,
    };
  }

  function renderVddGuideModal() {
    const data = buildVddGuideData(vddGuideErrorText);
    vddGuideTabsAllowed = data.allowedTabs;
    if (!vddGuideTabsAllowed.includes(vddGuideTab)) {
      vddGuideTab = data.defaultTab;
    }

    document.getElementById("vddGuideTitle").textContent = data.title;
    document.getElementById("vddGuideSubtitle").textContent = data.subtitle;
    const isReboot = isVddRebootMessage(vddGuideErrorText);
    document.getElementById("vddGuideErrorBox").textContent = `${isReboot ? "状态说明" : "错误详情"}：${vddGuideErrorText || "未知错误"}`;

    document.querySelectorAll("#vddGuideTabs .chip").forEach((chip) => {
      const key = chip.dataset.tab;
      const visible = vddGuideTabsAllowed.includes(key);
      chip.classList.toggle("hidden", !visible);
      chip.classList.toggle("selected", key === vddGuideTab);
    });

    const container = document.getElementById("vddGuideSteps");
    container.replaceChildren();
    const list = data.sections[vddGuideTab] || [];
    for (const step of list) {
      const card = document.createElement("div");
      card.className = "vdd-step-card";

      const head = document.createElement("div");
      head.className = "vdd-step-head";

      const title = document.createElement("div");
      title.className = "vdd-step-title";
      title.textContent = step.title;
      head.appendChild(title);

      if (step.cmd) {
        const copyBtn = document.createElement("button");
        copyBtn.type = "button";
        copyBtn.className = "btn btn-xs btn-outline";
        copyBtn.textContent = step.copyLabel || "复制命令";
        copyBtn.onclick = () => copyPlainText(step.cmd, `已${step.copyLabel || "复制命令"}`);
        head.appendChild(copyBtn);
      }
      card.appendChild(head);

      if (step.desc) {
        const desc = document.createElement("p");
        desc.className = "vdd-step-desc";
        desc.textContent = step.desc;
        card.appendChild(desc);
      }

      if (step.cmd) {
        const pre = document.createElement("pre");
        pre.className = "vdd-cmd-box";
        pre.textContent = step.cmd;
        card.appendChild(pre);
      }

      container.appendChild(card);
    }
  }

  function openVddGuideModal(errMsg) {
    const modal = document.getElementById("vddGuideModal");
    if (!modal) return false;
    vddGuideErrorText = String(errMsg || "").trim() || "未知错误";
    const data = buildVddGuideData(vddGuideErrorText);
    vddGuideTab = data.defaultTab;
    renderVddGuideModal();
    document.getElementById("toast")?.classList.add("hidden");
    modal.classList.remove("hidden");
    return true;
  }

  function closeVddGuideModal() {
    document.getElementById("vddGuideModal")?.classList.add("hidden");
  }

  document.querySelectorAll("#vddGuideTabs .chip").forEach((chip) => {
    chip.onclick = () => {
      const next = chip.dataset.tab;
      if (!vddGuideTabsAllowed.includes(next) || next === vddGuideTab) return;
      vddGuideTab = next;
      renderVddGuideModal();
    };
  });
  document.getElementById("vddGuideCloseBtn").onclick = closeVddGuideModal;
  document.getElementById("vddGuideCancelBtn").onclick = closeVddGuideModal;
  bindModalBackdropDismiss("vddGuideModal", closeVddGuideModal);
  document.getElementById("vddGuideCopyAllBtn").onclick = async () => {
    const data = buildVddGuideData(vddGuideErrorText);
    const list = data.sections[vddGuideTab] || [];
    const lines = [
      `错误详情：${vddGuideErrorText}`,
      "",
      ...list.flatMap((s) => [s.title, s.desc || "", s.cmd || "", ""].filter(Boolean)),
    ];
    await copyPlainText(lines.join("\r\n"), "已复制错误信息与完整安装步骤");
  };
  document.getElementById("vddGuideRetryBtn").onclick = async () => {
    closeVddGuideModal();
    await installVirtualDisplayDriver(document.getElementById("installVddBtn"));
  };

  let vddInstallInFlight = false;
  async function installVirtualDisplayDriver(triggerBtn) {
    if (vddInstallInFlight) return;
    vddInstallInFlight = true;
    if (triggerBtn) triggerBtn.disabled = true;
    showToast("正在安装并配置虚拟显示器驱动...");
    try {
      const snap = await appApi().ControlService("install_vdd");
      currentSnapshot = snap;
      renderStatusOverview(snap);
      if (snap?.vddInstalled) {
        closeVddGuideModal();
        showToast(`虚拟显示器驱动已就绪：${snap.vddDetail || "OK"}`);
      } else {
        showToast("虚拟显示器驱动安装操作已执行，请点击刷新确认状态");
      }
    } catch (err) {
      const errMsg = err?.message || String(err);
      const isReboot = isVddRebootMessage(errMsg);
      const detailEl = document.getElementById("vddSettingsDetail");
      if (detailEl) {
        detailEl.textContent = isReboot ? `待重启生效：${errMsg}` : `安装失败：${errMsg}`;
      }
      if (!openVddGuideModal(errMsg)) {
        showToast(isReboot ? errMsg : `安装驱动失败：${errMsg}`, !isReboot);
      }
    } finally {
      vddInstallInFlight = false;
      if (triggerBtn) triggerBtn.disabled = false;
    }
  }

  document.getElementById("metricVddBadge").onclick = async () => {
    const localOs = normalizeHostOSClient(currentSnapshot?.hostOs);
    if (localOs === "darwin" || localOs === "linux") return;
    if (currentSnapshot?.vddInstalled) return;
    await installVirtualDisplayDriver(document.getElementById("installVddBtn"));
  };

  async function requestDarwinPermission(kind) {
    try {
      const perms = await appApi().RequestMacPermission(kind);
      if (currentSnapshot) {
        currentSnapshot.macPermissions = perms;
        renderStatusOverview(currentSnapshot);
      }
      if (kind === "full_disk") {
        const ok = Boolean(perms?.fullDiskAccessGranted);
        showToast(
          ok
            ? "完全磁盘访问权限已开启"
            : "请在系统设置「完全磁盘访问权限」中开启 LDQ远程（若列表中暂无，可点左下角“+”选择「应用程序/LDQ远程」）",
          !ok
        );
        return;
      }
      const targetName = kind === "screen" ? "屏幕录制" : "辅助功能";
      const ok = kind === "screen" ? perms?.screenRecordingGranted : perms?.accessibilityGranted;
      showToast(ok ? `${targetName}权限已开启` : `请在系统设置中勾选 LDQ远程 的「${targetName}」权限`, !ok);
    } catch (err) {
      showToast(`打开隐私设置失败：${err?.message || err}`, true);
    }
  }

  document.getElementById("metricMacPermBadge")?.addEventListener("click", async () => {
    const p = currentSnapshot?.macPermissions;
    if (!p || (p.screenRecordingGranted && p.accessibilityGranted)) return;
    const kind = !p.accessibilityGranted ? "accessibility" : "screen";
    await requestDarwinPermission(kind);
  });

  document.getElementById("reqMacScreenBtn")?.addEventListener("click", async () => {
    await requestDarwinPermission("screen");
  });

  document.getElementById("reqMacAccessBtn")?.addEventListener("click", async () => {
    await requestDarwinPermission("accessibility");
  });

  document.getElementById("reqMacFullDiskBtn")?.addEventListener("click", async () => {
    await requestDarwinPermission("full_disk");
  });

  document.getElementById("upgradeMacDaemonBtn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    const wasRepair = Boolean(currentSnapshot?.macPermissions?.systemDaemonNeedsRepair);
    try {
      btn.disabled = true;
      const snap = await appApi().ControlService("upgrade_system_daemon");
      currentSnapshot = snap;
      syncFormFromSnapshot(snap);
      renderStatusOverview(snap);
      showToast(wasRepair ? "已修复并更新 macOS 系统级服务（开机未登录也可控）" : "已升级为 macOS 系统级服务（开机未登录也可控）");
    } catch (err) {
      showToast(`${wasRepair ? "修复" : "升级"}系统服务失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("upgradeLinuxDaemonBtn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    try {
      btn.disabled = true;
      const snap = await appApi().ControlService("upgrade_system_daemon");
      currentSnapshot = snap;
      syncFormFromSnapshot(snap);
      renderStatusOverview(snap);
      showToast("已升级为 Linux 系统级服务（开机未登录与锁屏界面均可控）");
    } catch (err) {
      showToast(`升级系统服务失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("installVddBtn").onclick = async (e) => {
    await installVirtualDisplayDriver(e.currentTarget);
  };

  const openSoundBtn = document.getElementById("openSoundSettingsBtn");
  if (openSoundBtn) {
    openSoundBtn.onclick = async () => {
      await handleOpenVbCableSoundSettings(openSoundBtn);
    };
  }
  const refreshVbBtn = document.getElementById("refreshVbCableBtn");
  if (refreshVbBtn) {
    refreshVbBtn.onclick = async () => {
      await refreshVbCableStatus(true);
    };
  }
  const installVbBtn = document.getElementById("installVbCableBtn");
  if (installVbBtn) {
    installVbBtn.onclick = async () => {
      await handleInstallVbCableClick(installVbBtn);
    };
  }
  const refreshMacAudioBtn = document.getElementById("refreshMacAudioBtn");
  if (refreshMacAudioBtn) {
    refreshMacAudioBtn.onclick = async () => {
      await refreshMacAudioDriverStatus(true);
    };
  }
  const installMacAudioBtn = document.getElementById("installMacAudioBtn");
  if (installMacAudioBtn) {
    installMacAudioBtn.onclick = async () => {
      await handleInstallMacAudioDriverClick(installMacAudioBtn);
    };
  }
  const uninstallMacAudioBtn = document.getElementById("uninstallMacAudioBtn");
  if (uninstallMacAudioBtn) {
    uninstallMacAudioBtn.onclick = async () => {
      await handleUninstallMacAudioDriverClick(uninstallMacAudioBtn);
    };
  }

  document.getElementById("addClientBtn").onclick = async (e) => {
    const btn = e.currentTarget;
    const inp = document.getElementById("newClientFpInput");
    const raw = inp.value.trim();
    if (!raw) return;
    try {
      btn.disabled = true;
      const snap = await appApi().AddAllowClient(raw);
      inp.value = "";
      currentSnapshot = snap;
      syncFormFromSnapshot(snap);
      renderStatusOverview(snap);
      showToast("已添加设备白名单并应用到服务");
    } catch (err) {
      showToast(`添加失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  };

  document.getElementById("autostartToggle").onchange = async (e) => {
    const want = e.currentTarget.checked;
    try {
      const actual = await appApi().SetAutostart(want);
      e.currentTarget.checked = actual;
      showToast(actual ? "已开启控制台开机托盘自启" : "已关闭控制台开机托盘自启");
    } catch (err) {
      e.currentTarget.checked = !want;
      showToast(`设置自启失败：${err?.message || err}`, true);
    }
  };

  document.getElementById("serviceAutostartToggle").onchange = async (e) => {
    const chk = e.currentTarget;
    const want = chk.checked;
    try {
      chk.disabled = true;
      const snap = await appApi().SetServiceAutostart(want);
      currentSnapshot = snap;
      syncFormFromSnapshot(snap);
      renderStatusOverview(snap);
      showToast(snap.serviceAutostart ? "已开启后台被控服务开机自启" : "已关闭后台被控服务开机自启");
    } catch (err) {
      chk.checked = !want;
      showToast(`设置后台服务自启失败：${err?.message || err}`, true);
    } finally {
      chk.disabled = !(currentSnapshot?.serviceInstalled);
    }
  };

  document.getElementById("openLogFolderBtn").onclick = () => appApi().OpenLogFolder();
  wireRemoteClientEvents();
}

function formatBytesHuman(n) {
  const bytes = Number(n) || 0;
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function stripDefaultPortFromSpec(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return "";
  if (trimmed.startsWith("[")) {
    const closeIdx = trimmed.indexOf("]");
    if (closeIdx > 0) return trimmed.slice(1, closeIdx);
  }
  const firstColon = trimmed.indexOf(":");
  const lastColon = trimmed.lastIndexOf(":");
  if (firstColon >= 0 && firstColon === lastColon) {
    return trimmed.slice(0, firstColon);
  }
  return trimmed;
}

function isHostMirroringTunnelServer(host, tunnelServer, tunnelPort = 34880) {
  const cleanHost = String(host || "").trim().toLowerCase();
  const cleanServer = String(tunnelServer || "").trim().toLowerCase();
  if (!cleanHost || !cleanServer) return false;
  if (cleanHost === cleanServer) return true;
  const bareHost = stripDefaultPortFromSpec(cleanHost);
  const port = Number(tunnelPort) > 0 ? Number(tunnelPort) : 34880;
  return cleanServer
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean)
    .some((entry) => {
      const entryBare = stripDefaultPortFromSpec(entry);
      const entryWithPort = entry.includes(":") ? entry : `${entry}:${port}`;
      return cleanHost === entry || cleanHost === entryWithPort || bareHost === entryBare;
    });
}

function transportModeLabel(mode) {
  switch (mode) {
    case "RELAY_ONLY":
      return "服务器中继";
    case "DIRECT_TCP":
      return "RDP 直连";
    default:
      return "UDP P2P";
  }
}

async function refreshClientSnapshot() {
  const api = appApi();
  if (!api || !api.GetRemoteClientSnapshot) return;
  try {
    const snap = await api.GetRemoteClientSnapshot();
    currentClientSnap = snap;
    if (Array.isArray(snap.relayPool) && !relayPoolEditor.hasPendingEdits() && !relayPoolEditor.isReordering()) {
      currentRelayPool = snap.relayPool;
      relayPoolEditor.syncFromPool(currentRelayPool);
      refreshAllRelaySelectors();
    }
    renderRemoteClientUI(snap);
  } catch (err) {
    if (!currentClientSnap) {
      showToast(`读取远端主机列表失败：${err?.message || err}`, true);
    }
  }
}

async function probeRemoteHosts(force = false) {
  const api = appApi();
  if (!api || !api.ProbeRemoteHosts) return;
  if (hostProbeInFlight) return;
  const now = Date.now();
  const minInterval = force ? 1400 : 12000;
  if (now - lastHostProbeAtMs < minInterval) return;

  const btn = document.getElementById("refreshRemoteStatusBtn");
  hostProbeInFlight = true;
  if (btn && force) {
    btn.disabled = true;
    btn.textContent = "检测中...";
  }
  try {
    const snap = await api.ProbeRemoteHosts();
    lastHostProbeAtMs = Date.now();
    if (snap) {
      currentClientSnap = snap;
      renderRemoteClientUI(snap);
      if (Array.isArray(snap.peerUnpairedNames) && snap.peerUnpairedNames.length > 0) {
        if (detailCardProfileId && !findRemoteProfileById(detailCardProfileId, snap)) {
          closeDeviceDetailCardModal();
        }
        if (pfModalProfileId && !findRemoteProfileById(pfModalProfileId, snap)) {
          closePortForwardModal();
        }
        if (dmModalProfileId && !findRemoteProfileById(dmModalProfileId, snap)) {
          closeDiskMountModal();
        }
        if (editingRemoteProfileId && !findRemoteProfileById(editingRemoteProfileId, snap)) {
          closeRemoteEditorModal();
        }
        showToast(`对方已解除配对，已自动移除：${snap.peerUnpairedNames.join("、")}`);
        void refreshSnapshot(false);
      }
    }
  } catch {
    // Keep existing cached statuses silently on transient probe failure.
  } finally {
    hostProbeInFlight = false;
    if (btn) {
      btn.disabled = false;
      btn.textContent = "刷新";
    }
  }
}

function getActiveSessions(snap = currentClientSnap) {
  const list = Array.isArray(snap?.sessions) ? snap.sessions.filter((s) => s && s.active) : [];
  if (list.length > 0) return list;
  return snap?.session?.active ? [snap.session] : [];
}

function findActiveSessionByProfileId(profileId, snap = currentClientSnap) {
  if (!profileId) return null;
  return getActiveSessions(snap).find((s) => s.profileId === profileId) || null;
}

function isProfileConnecting(profileId) {
  return Boolean(profileId && ddConnectingProfileIds.has(profileId));
}

function renderRemoteClientUI(snap) {
  if (!snap) return;
  const sessions = getActiveSessions(snap);
  const standalonePFs = getStandalonePortForwards(snap);
  const activeMounts = getStandaloneMounts(snap).filter((m) => m.mounted || m.connecting);
  const liveDot = document.getElementById("navRemoteLiveDot");
  if (liveDot) {
    liveDot.classList.toggle("hidden", sessions.length === 0 && standalonePFs.length === 0 && activeMounts.length === 0);
  }

  renderActiveRemoteCard(sessions);
  renderActivePortForwardCard(standalonePFs);
  renderActiveDiskMountCard(activeMounts);
  renderRemoteHostList(
    snap.profiles || [],
    sessions,
    snap.hostStatuses || {},
    snap.wallpapers || {}
  );
  if (currentSnapshot?.authorizedClients) {
    renderClients(currentSnapshot.authorizedClients);
  }
  if (detailCardProfileId) {
    const ddModal = document.getElementById("deviceDetailModal");
    if (ddModal && !ddModal.classList.contains("hidden")) {
      renderDeviceDetailCard();
    }
  }
  if (editingRemoteProfileId) {
    const edModal = document.getElementById("remoteEditorModal");
    if (edModal && !edModal.classList.contains("hidden") && editingRemoteSection === "ALL") {
      renderControlledStatusPanel(editingRemoteProfileId, "re");
    }
  }
  if (pfModalProfileId) {
    const pfModal = document.getElementById("portForwardModal");
    if (pfModal && !pfModal.classList.contains("hidden")) {
      if (!findRemoteProfileById(pfModalProfileId, snap)) {
        closePortForwardModal();
      } else {
        renderPortForwardModal(true);
      }
    }
  }
  if (dmModalProfileId) {
    const dmModal = document.getElementById("diskMountModal");
    if (dmModal && !dmModal.classList.contains("hidden")) {
      if (!findRemoteProfileById(dmModalProfileId, snap)) {
        closeDiskMountModal();
      } else {
        renderDiskMountModal(true);
      }
    }
  }
  syncFileTransferAvailability();
}

function normalizeFpHex(fp) {
  return String(fp || "").toLowerCase().replace(/[^0-9a-f]/g, "");
}

function isControllerSelf(ctrl, localFingerprint) {
  const a = normalizeFpHex(ctrl?.clientFp);
  const b = normalizeFpHex(localFingerprint);
  if (a.length < 8 || b.length < 8) return false;
  return b.startsWith(a) || a.startsWith(b);
}

function findExternalControllers(controllers, localFingerprint) {
  if (!Array.isArray(controllers) || controllers.length === 0) return [];
  return controllers.filter((c) => !isControllerSelf(c, localFingerprint));
}

function visibleControllersForHost(controllers, localFingerprint, hasActiveSessionForHost) {
  if (!Array.isArray(controllers) || controllers.length === 0) return [];
  if (hasActiveSessionForHost || normalizeFpHex(localFingerprint).length < 8) {
    return controllers;
  }
  return findExternalControllers(controllers, localFingerprint);
}

function formatControlledBadge(controllers, localFingerprint) {
  if (!Array.isArray(controllers) || controllers.length === 0) return "";
  const allSelf = Boolean(normalizeFpHex(localFingerprint)) &&
    controllers.every((c) => isControllerSelf(c, localFingerprint));
  return allSelf ? "本机远控中" : `${controllers.length}`;
}

function formatControllerProtocolLabel(proto) {
  const clean = String(proto || "").trim().toLowerCase();
  if (clean === "rdp") return "RDP";
  if (clean === "stream") return "串流";
  return "远程控制";
}

function formatControllerElapsed(startedAtMs, nowMs = Date.now()) {
  const start = Number(startedAtMs) || 0;
  if (start <= 0) return "00:00:00";
  const sec = Math.max(0, Math.floor((nowMs - start) / 1000));
  const h = String(Math.floor(sec / 3600)).padStart(2, "0");
  const m = String(Math.floor((sec % 3600) / 60)).padStart(2, "0");
  const s = String(sec % 60).padStart(2, "0");
  return `${h}:${m}:${s}`;
}

function formatTakeoverConfirmMessage(externalControllers) {
  if (!Array.isArray(externalControllers) || externalControllers.length === 0) {
    return "继续进入将接管该设备并断开当前控制端连接。";
  }
  if (externalControllers.length === 1) {
    const c = externalControllers[0];
    const name = (c?.deviceName || "").trim() || "其他设备";
    const proto = formatControllerProtocolLabel(c?.protocol);
    return `当前正由 ${name} 远控（${proto}），继续进入将接管该设备并断开对方连接。`;
  }
  const names = externalControllers.map((c) => (c?.deviceName || "").trim() || "未知设备").join("、");
  return `当前有 ${externalControllers.length} 台设备（${names}）正在远控此设备，继续进入将接管并断开对方连接。`;
}

function openTakeoverConfirmModal(externalControllers, onConfirm) {
  const modal = document.getElementById("takeoverConfirmModal");
  const desc = document.getElementById("takeoverConfirmDesc");
  if (!modal || !desc) {
    void onConfirm();
    return;
  }
  desc.textContent = formatTakeoverConfirmMessage(externalControllers);
  pendingTakeoverConfirmFn = onConfirm;
  modal.classList.remove("hidden");
}

function closeTakeoverConfirmModal() {
  pendingTakeoverConfirmFn = null;
  document.getElementById("takeoverConfirmModal")?.classList.add("hidden");
}

function formatStopServiceConfirmMessage() {
  if (isHostRemoteControlled()) {
    return "当前主机正在被远程控制。停止后台服务会立即中断远程桌面与文件传输，且远程端将无法重新连接，必须在主机端手动再次启动服务。是否确认停止？";
  }
  return "停止后台服务后，本机将不再响应其他设备的远程桌面连接与文件传输请求，直到再次手动启动服务。是否确认停止？";
}

function openStopServiceConfirmModal(onConfirm) {
  const modal = document.getElementById("stopServiceConfirmModal");
  const desc = document.getElementById("stopServiceConfirmDesc");
  if (!modal || !desc) {
    return;
  }
  desc.textContent = formatStopServiceConfirmMessage();
  pendingStopServiceConfirmFn = onConfirm;
  modal.classList.remove("hidden");
  document.getElementById("stopServiceCancelBtn")?.focus({ preventScroll: true });
}

function closeStopServiceConfirmModal() {
  pendingStopServiceConfirmFn = null;
  document.getElementById("stopServiceConfirmModal")?.classList.add("hidden");
}

function syncControlledElapsedTimer() {
  const hasVisibleTimers = Array.from(
    document.querySelectorAll(".controlled-list [data-ctrl-started-ms]")
  ).some((el) => {
    const card = el.closest(".controlled-card");
    const list = el.closest(".controlled-list");
    return card && !card.classList.contains("hidden") && list && !list.classList.contains("hidden");
  });
  if (hasVisibleTimers) {
    if (!controlledElapsedTimer) {
      controlledElapsedTimer = setInterval(refreshControlledTimersOnly, 1000);
    }
  } else if (controlledElapsedTimer) {
    clearInterval(controlledElapsedTimer);
    controlledElapsedTimer = null;
  }
}

function stopControlledElapsedTimer() {
  syncControlledElapsedTimer();
}

function refreshControlledTimersOnly() {
  const now = Date.now();
  document.querySelectorAll(".controlled-list [data-ctrl-started-ms]").forEach((el) => {
    const startMs = Number(el.dataset.ctrlStartedMs) || 0;
    const protoLabel = el.dataset.ctrlProtoLabel || "远程控制";
    el.textContent = `${protoLabel} · 连接时长 ${formatControllerElapsed(startMs, now)}`;
  });
}

function buildControllerRowElement(ctrl, {
  localFp = "",
  now = Date.now(),
  kicking = false,
  disabled = false,
  kickBtnClass = "btn btn-xs btn-outline",
  kickTitle = "",
  onKick = null,
} = {}) {
  const row = document.createElement("div");
  row.className = "controlled-item";

  const left = document.createElement("div");
  left.className = "controlled-item-left";

  const devKind = normalizeDeviceKind(ctrl.deviceType) || inferDeviceKindFromName(ctrl.deviceName);
  if (devKind === "pc") {
    const ctrlOs = normalizeHostOSClient(ctrl.hostOs);
    const osBadge = document.createElement("span");
    osBadge.className = `device-os-badge${hostOsBadgeClassSuffix(ctrlOs)}`;
    osBadge.style.width = "24px";
    osBadge.style.height = "24px";
    osBadge.innerHTML = hostOsSvgIcon(ctrlOs, 12);
    left.appendChild(osBadge);
  } else {
    const badge = document.createElement("span");
    badge.className = "controlled-dev-badge is-android";
    badge.innerHTML = androidOsSvgIcon(14);
    left.appendChild(badge);
  }

  const meta = document.createElement("div");
  meta.className = "controlled-item-meta";

  const nameRow = document.createElement("div");
  nameRow.className = "controlled-item-name-row";
  const nameEl = document.createElement("span");
  nameEl.className = "controlled-item-name";
  nameEl.textContent = (ctrl.deviceName || "").trim() || ctrl.clientFingerprint || "未知设备";
  nameRow.appendChild(nameEl);

  if (localFp && isControllerSelf(ctrl, localFp)) {
    const selfTag = document.createElement("span");
    selfTag.className = "tag tag-success";
    selfTag.style.padding = "1px 6px";
    selfTag.style.fontSize = "10px";
    selfTag.textContent = "本机";
    nameRow.appendChild(selfTag);
  }

  const protoLabel = formatControllerProtocolLabel(ctrl.protocol);
  const subEl = document.createElement("div");
  subEl.className = "controlled-item-sub";
  if (ctrl.customSubText) {
    subEl.textContent = ctrl.customSubText;
  } else {
    subEl.dataset.ctrlStartedMs = String(ctrl.startedAtMs || 0);
    subEl.dataset.ctrlProtoLabel = protoLabel;
    subEl.textContent = `${protoLabel} · 连接时长 ${formatControllerElapsed(ctrl.startedAtMs, now)}`;
  }

  meta.appendChild(nameRow);
  meta.appendChild(subEl);
  left.appendChild(meta);
  row.appendChild(left);

  if (typeof onKick === "function") {
    const kickBtn = document.createElement("button");
    kickBtn.type = "button";
    kickBtn.className = kickBtnClass;
    if (kickTitle) kickBtn.title = kickTitle;
    kickBtn.disabled = disabled;
    kickBtn.textContent = kicking ? "断开中" : "断开";
    kickBtn.onclick = onKick;
    row.appendChild(kickBtn);
  }
  return row;
}

async function kickLocalController(sessionId = "") {
  if (localKickingSessionId) return;
  localKickingSessionId = sessionId || "__ALL__";
  renderLocalControlledCard(currentSnapshot);
  try {
    const nextSnap = await appApi().KickLocalController(sessionId || "");
    currentSnapshot = nextSnap;
    renderStatusOverview(nextSnap);
    showToast(sessionId ? "已断开该远控会话" : "已断开本机所有远控会话");
  } catch (err) {
    showToast(`断开失败：${err?.message || err}`, true);
  } finally {
    localKickingSessionId = "";
    if (currentSnapshot) {
      renderLocalControlledCard(currentSnapshot);
    }
  }
}

function readStoredCollapseFlag(storageKey) {
  try {
    return localStorage.getItem(storageKey) === "1";
  } catch {
    return false;
  }
}

function writeStoredCollapseFlag(storageKey, collapsed) {
  try {
    localStorage.setItem(storageKey, collapsed ? "1" : "0");
  } catch {}
}

function applyBannerCollapseUI({ cardId, headId, listId, toggleId, collapsed, itemLabel }) {
  const card = document.getElementById(cardId);
  const headEl = document.getElementById(headId);
  const listEl = document.getElementById(listId);
  const toggleBtn = document.getElementById(toggleId);
  const isCollapsed = Boolean(collapsed);
  if (card) card.classList.toggle("is-collapsed", isCollapsed);
  if (listEl) listEl.classList.toggle("hidden", isCollapsed);
  if (headEl) headEl.title = isCollapsed ? `点击展开${itemLabel}` : `点击收起${itemLabel}`;
  if (toggleBtn) {
    const label = isCollapsed ? `展开${itemLabel}` : `收起${itemLabel}`;
    toggleBtn.classList.toggle("is-collapsed", isCollapsed);
    toggleBtn.setAttribute("aria-expanded", isCollapsed ? "false" : "true");
    toggleBtn.setAttribute("aria-label", label);
    toggleBtn.title = isCollapsed ? "展开列表" : "收起列表";
  }
}

let localControlledCollapsed = readStoredCollapseFlag("ldq_local_controlled_collapsed");
let activeRemoteCollapsed = readStoredCollapseFlag("ldq_active_remote_collapsed");
let activePortForwardCollapsed = readStoredCollapseFlag("ldq_active_port_forward_collapsed");
let activeDiskMountCollapsed = readStoredCollapseFlag("ldq_active_disk_mount_collapsed");

function applyLocalControlledCollapseUI() {
  applyBannerCollapseUI({
    cardId: "localControlledCard",
    headId: "localControlledCardHead",
    listId: "localControlledList",
    toggleId: "toggleLocalControlledBtn",
    collapsed: localControlledCollapsed,
    itemLabel: "被控列表",
  });
}

function toggleLocalControlledCollapsed() {
  localControlledCollapsed = !localControlledCollapsed;
  writeStoredCollapseFlag("ldq_local_controlled_collapsed", localControlledCollapsed);
  applyLocalControlledCollapseUI();
  if (!localControlledCollapsed && currentSnapshot) {
    renderLocalControlledCard(currentSnapshot);
  }
}

function applyActiveRemoteCollapseUI() {
  applyBannerCollapseUI({
    cardId: "activeRemoteCard",
    headId: "activeRemoteCardHead",
    listId: "activeRemoteSessionList",
    toggleId: "toggleActiveRemoteBtn",
    collapsed: activeRemoteCollapsed,
    itemLabel: "远控列表",
  });
}

function toggleActiveRemoteCollapsed() {
  activeRemoteCollapsed = !activeRemoteCollapsed;
  writeStoredCollapseFlag("ldq_active_remote_collapsed", activeRemoteCollapsed);
  applyActiveRemoteCollapseUI();
  if (!activeRemoteCollapsed) {
    renderActiveRemoteCard(getActiveSessions());
  }
}

function applyActivePortForwardCollapseUI() {
  applyBannerCollapseUI({
    cardId: "activePortForwardCard",
    headId: "activePortForwardCardHead",
    listId: "activePortForwardList",
    toggleId: "toggleActivePortForwardBtn",
    collapsed: activePortForwardCollapsed,
    itemLabel: "端口映射列表",
  });
}

function toggleActivePortForwardCollapsed() {
  activePortForwardCollapsed = !activePortForwardCollapsed;
  writeStoredCollapseFlag("ldq_active_port_forward_collapsed", activePortForwardCollapsed);
  applyActivePortForwardCollapseUI();
}

function applyActiveDiskMountCollapseUI() {
  applyBannerCollapseUI({
    cardId: "activeDiskMountCard",
    headId: "activeDiskMountCardHead",
    listId: "activeDiskMountList",
    toggleId: "toggleActiveDiskMountBtn",
    collapsed: activeDiskMountCollapsed,
    itemLabel: "磁盘挂载列表",
  });
}

function toggleActiveDiskMountCollapsed() {
  activeDiskMountCollapsed = !activeDiskMountCollapsed;
  writeStoredCollapseFlag("ldq_active_disk_mount_collapsed", activeDiskMountCollapsed);
  applyActiveDiskMountCollapseUI();
}

function renderLocalControlledCard(snap) {
  const card = document.getElementById("localControlledCard");
  const iconEl = document.getElementById("localControlledIcon");
  const countTag = document.getElementById("localControlledCountTag");
  const kickAllBtn = document.getElementById("kickAllLocalControllersBtn");
  const listEl = document.getElementById("localControlledList");
  if (!card || !listEl) return;

  const ctrls = Array.isArray(snap?.activeControllers) ? snap.activeControllers : [];
  const controlled = Boolean(snap?.remoteControlled || ctrls.length > 0);
  if (!controlled) {
    card.classList.add("hidden");
    listEl.innerHTML = "";
    if (kickAllBtn) kickAllBtn.classList.add("hidden");
    syncControlledElapsedTimer();
    return;
  }

  const canKickFallback = Boolean(snap?.pipeConnected && snap?.hostRunning);
  card.classList.remove("hidden");
  if (iconEl) {
    iconEl.innerHTML = controlledStatusSvgIcon(15, "currentColor");
  }
  if (countTag) {
    if (ctrls.length > 0) {
      countTag.textContent = `${ctrls.length} 台`;
      countTag.classList.remove("hidden");
    } else {
      countTag.classList.add("hidden");
    }
  }
  if (kickAllBtn) {
    const showAll = ctrls.length > 0 || canKickFallback;
    kickAllBtn.classList.toggle("hidden", !showAll);
    kickAllBtn.disabled = Boolean(localKickingSessionId);
    kickAllBtn.textContent = localKickingSessionId === "__ALL__" ? "断开中..." : "全部断开";
    kickAllBtn.onclick = () => void kickLocalController("");
  }

  applyLocalControlledCollapseUI();
  if (localControlledCollapsed) {
    syncControlledElapsedTimer();
    return;
  }

  const localFp = currentClientSnap?.localFingerprint || "";
  const now = Date.now();
  listEl.innerHTML = "";
  if (ctrls.length > 0) {
    ctrls.forEach((ctrl) => {
      const kickingThis = localKickingSessionId === ctrl.sessionId || localKickingSessionId === "__ALL__";
      const row = buildControllerRowElement(ctrl, {
        localFp,
        now,
        kicking: kickingThis,
        disabled: Boolean(localKickingSessionId),
        kickBtnClass: "btn btn-xs btn-danger-outline",
        onKick: () => void kickLocalController(ctrl.sessionId || ""),
      });
      listEl.appendChild(row);
    });
  } else {
    const fallbackRow = buildControllerRowElement({
      deviceName: "远程控制端",
      deviceType: "pc",
      protocol: "rdp",
      customSubText: canKickFallback ? "正在控制本机桌面" : "外部 RDP / 系统远程桌面控制中",
    }, {
      kicking: localKickingSessionId === "__ALL__",
      disabled: Boolean(localKickingSessionId),
      kickBtnClass: "btn btn-xs btn-danger-outline",
      onKick: canKickFallback ? () => void kickLocalController("") : null,
    });
    listEl.appendChild(fallbackRow);
  }
  syncControlledElapsedTimer();
}

let localKillingTerminalId = "";
let localRenamingTerminalId = "";
let localDraggingTerminalId = "";
let localTerminalsCollapsed = (() => {
  try {
    return localStorage.getItem("ldq_local_terminals_collapsed") === "1";
  } catch {
    return false;
  }
})();

function applyLocalTerminalsCollapseUI() {
  const card = document.getElementById("localTerminalsCard");
  const headEl = document.getElementById("localTerminalsCardHead");
  const listEl = document.getElementById("localTerminalsList");
  const toggleBtn = document.getElementById("toggleLocalTerminalsBtn");
  const collapsed = Boolean(localTerminalsCollapsed);
  if (card) card.classList.toggle("is-collapsed", collapsed);
  if (listEl) listEl.classList.toggle("hidden", collapsed);
  if (headEl) headEl.title = collapsed ? "点击展开终端列表" : "点击收起终端列表";
  if (toggleBtn) {
    const label = collapsed ? "展开终端列表" : "收起终端列表";
    toggleBtn.classList.toggle("is-collapsed", collapsed);
    toggleBtn.setAttribute("aria-expanded", collapsed ? "false" : "true");
    toggleBtn.setAttribute("aria-label", label);
    toggleBtn.title = collapsed ? "展开列表" : "收起列表";
  }
}

function toggleLocalTerminalsCollapsed() {
  localTerminalsCollapsed = !localTerminalsCollapsed;
  try {
    localStorage.setItem("ldq_local_terminals_collapsed", localTerminalsCollapsed ? "1" : "0");
  } catch {}
  if (localTerminalsCollapsed) {
    localRenamingTerminalId = "";
    applyLocalTerminalsCollapseUI();
    return;
  }
  applyLocalTerminalsCollapseUI();
  if (currentSnapshot) {
    renderLocalTerminalsCard(currentSnapshot);
  }
}

async function reorderLocalTerminalSessions(sessionIds) {
  const api = appApi();
  if (!api || !api.ReorderLocalTerminalSessions || !Array.isArray(sessionIds) || sessionIds.length < 2) return;
  try {
    const nextSnap = await api.ReorderLocalTerminalSessions(sessionIds);
    currentSnapshot = nextSnap;
    renderStatusOverview(nextSnap);
  } catch (err) {
    showToast(`调整终端顺序失败：${err?.message || err}`, true);
    if (currentSnapshot) renderLocalTerminalsCard(currentSnapshot);
  }
}

async function renameLocalTerminalSession(sessionId, title) {
  const api = appApi();
  if (!api || !api.RenameLocalTerminalSession || !sessionId) return;
  try {
    const nextSnap = await api.RenameLocalTerminalSession(sessionId, String(title || "").trim());
    currentSnapshot = nextSnap;
    renderStatusOverview(nextSnap);
  } catch (err) {
    showToast(`重命名终端失败：${err?.message || err}`, true);
  }
}

async function killLocalTerminalSession(sessionId = "") {
  const api = appApi();
  if (!api || !api.KillLocalTerminalSession || localKillingTerminalId) return;
  localKillingTerminalId = sessionId || "__ALL__";
  if (currentSnapshot) renderLocalTerminalsCard(currentSnapshot);
  try {
    const nextSnap = await api.KillLocalTerminalSession(sessionId || "*");
    currentSnapshot = nextSnap;
    renderStatusOverview(nextSnap);
    showToast(sessionId ? "已结束该远程终端会话" : "已结束本机所有远程终端会话");
  } catch (err) {
    showToast(`结束终端失败：${err?.message || err}`, true);
  } finally {
    localKillingTerminalId = "";
    if (currentSnapshot) renderLocalTerminalsCard(currentSnapshot);
  }
}

function formatTerminalElapsed(createdAtMs) {
  const sec = Math.max(0, Math.floor((Date.now() - Number(createdAtMs || 0)) / 1000));
  if (sec < 60) return `${sec} 秒`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min} 分钟`;
  const hr = Math.floor(min / 60);
  return `${hr} 小时 ${min % 60} 分`;
}

async function openLocalTerminalWindow(focusSessionId = "") {
  const api = appApi();
  if (!api || !api.OpenLocalTerminalWindow) return;
  try {
    await api.OpenLocalTerminalWindow(String(focusSessionId || "").trim());
  } catch (err) {
    showToast(`打开本机终端失败：${err?.message || err}`, true);
  }
}

async function openLocalTerminalSession(sessionId, title) {
  const api = appApi();
  if (!api || !api.OpenLocalTerminalSession || !sessionId) return;
  try {
    await api.OpenLocalTerminalSession(sessionId, String(title || "").trim());
  } catch (err) {
    showToast(`打开本机终端失败：${err?.message || err}`, true);
  }
}

async function openLocalTerminalSessionInHost(sessionId, title) {
  const api = appApi();
  if (!api || !api.OpenLocalTerminalSessionInHost || !sessionId) return;
  try {
    await api.OpenLocalTerminalSessionInHost(sessionId, String(title || "").trim());
  } catch (err) {
    showToast(`打开外部终端失败：${err?.message || err}`, true);
  }
}

async function installWindowsTerminalProfile() {
  const api = appApi();
  if (!api || !api.InstallWindowsTerminalProfile) return;
  try {
    await api.InstallWindowsTerminalProfile();
    showToast("已向 Windows Terminal 添加「LDQ 远程托管终端」配置");
  } catch (err) {
    showToast(`配置失败：${err?.message || err}`, true);
  }
}

function renderLocalTerminalsCard(snap) {
  const card = document.getElementById("localTerminalsCard");
  const iconEl = document.getElementById("localTerminalsIcon");
  const countTag = document.getElementById("localTerminalsCountTag");
  const wtBtn = document.getElementById("installWtProfileBtn");
  const killAllBtn = document.getElementById("killAllLocalTerminalsBtn");
  const listEl = document.getElementById("localTerminalsList");
  if (!card || !listEl) return;

  const list = Array.isArray(snap?.activeTerminalSessions)
    ? snap.activeTerminalSessions.filter((s) => s && s.state === "running")
    : [];
  if (list.length === 0) {
    card.classList.add("hidden");
    listEl.innerHTML = "";
    return;
  }

  card.classList.remove("hidden");
  if (iconEl) iconEl.innerHTML = terminalSvgIcon(15, "currentColor");
  if (countTag) {
    countTag.textContent = `${list.length} 个`;
    countTag.classList.remove("hidden");
  }
  const localTermOS = normalizeHostOSClient(snap?.hostOs);
  const isDarwinLocal = localTermOS === "darwin";
  const isLinuxLocal = localTermOS === "linux";
  const isUnixLocal = isDarwinLocal || isLinuxLocal;
  if (wtBtn) {
    wtBtn.classList.toggle("hidden", isUnixLocal);
    wtBtn.onclick = () => void installWindowsTerminalProfile();
  }
  if (killAllBtn) {
    killAllBtn.classList.toggle("hidden", list.length <= 1);
    killAllBtn.disabled = Boolean(localKillingTerminalId);
    killAllBtn.textContent = localKillingTerminalId === "__ALL__" ? "结束中..." : "全部结束";
    killAllBtn.onclick = () => void killLocalTerminalSession("");
  }

  applyLocalTerminalsCollapseUI();
  if (localTerminalsCollapsed) {
    return;
  }

  if (localDraggingTerminalId) {
    return;
  }
  if (localRenamingTerminalId && list.some((s) => s.sessionId === localRenamingTerminalId)) {
    return;
  }
  localRenamingTerminalId = "";

  listEl.innerHTML = "";
  list.forEach((ts) => {
    const row = document.createElement("div");
    row.className = "active-pf-item local-term-item";
    row.dataset.sessionId = ts.sessionId;

    if (list.length > 1) {
      const handle = document.createElement("span");
      handle.className = "local-term-drag-handle";
      handle.title = "按住上下拖动调整顺序，同步至控制端";
      handle.innerHTML = `<svg viewBox="0 0 1024 1024" width="14" height="14" aria-hidden="true"><path d="M153.6 237.056a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z m0 307.2a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z m0 307.2a32.256 32.256 0 0 1 0-64h716.8a32.256 32.256 0 0 1 0 64z" fill="currentColor"></path></svg>`;
      row.appendChild(handle);

      row.addEventListener("pointerdown", (ev) => {
        if (ev.button !== 0 || localRenamingTerminalId) return;
        const t = ev.target;
        if (t && (t.closest("button") || t.closest("input") || t.closest("a"))) return;
        // Prevent WKWebView on macOS from starting native text selection across rows while dragging.
        ev.preventDefault();
        const startY = ev.clientY;
        const pointerId = ev.pointerId;
        let dragging = false;
        let initialIds = Array.from(listEl.querySelectorAll(".local-term-item")).map((el) => el.dataset.sessionId || "");
        let lastAnchorY = startY;

        const onSelectStart = (sev) => {
          sev.preventDefault();
        };

        const onMove = (mev) => {
          if (mev.pointerId !== pointerId) return;
          if (!dragging) {
            if (Math.abs(mev.clientY - startY) < 6) return;
            dragging = true;
            localDraggingTerminalId = ts.sessionId;
            row.classList.add("is-dragging");
            document.body.classList.add("is-reordering-local-terms");
            try { window.getSelection?.()?.removeAllRanges?.(); } catch (_) {}
            try { row.setPointerCapture(pointerId); } catch (_) {}
          }
          mev.preventDefault();
          const dy = mev.clientY - lastAnchorY;
          row.style.transform = `translateY(${dy}px)`;

          const siblings = Array.from(listEl.querySelectorAll(".local-term-item"));
          const myIdx = siblings.indexOf(row);
          if (myIdx < 0) return;
          const prev = myIdx > 0 ? siblings[myIdx - 1] : null;
          const next = myIdx < siblings.length - 1 ? siblings[myIdx + 1] : null;
          if (prev) {
            const pr = prev.getBoundingClientRect();
            if (mev.clientY < pr.top + pr.height * 0.5) {
              const oldTop = row.getBoundingClientRect().top;
              listEl.insertBefore(row, prev);
              lastAnchorY += row.getBoundingClientRect().top - oldTop;
              row.style.transform = `translateY(${mev.clientY - lastAnchorY}px)`;
              return;
            }
          }
          if (next) {
            const nr = next.getBoundingClientRect();
            if (mev.clientY > nr.top + nr.height * 0.5) {
              const oldTop = row.getBoundingClientRect().top;
              listEl.insertBefore(row, next.nextSibling);
              lastAnchorY += row.getBoundingClientRect().top - oldTop;
              row.style.transform = `translateY(${mev.clientY - lastAnchorY}px)`;
            }
          }
        };

        const finish = (fev) => {
          if (fev && fev.pointerId !== pointerId) return;
          window.removeEventListener("pointermove", onMove);
          window.removeEventListener("pointerup", finish);
          window.removeEventListener("pointercancel", finish);
          document.removeEventListener("selectstart", onSelectStart);
          document.body.classList.remove("is-reordering-local-terms");
          if (!dragging) return;
          dragging = false;
          row.classList.remove("is-dragging");
          row.style.transform = "";
          try { row.releasePointerCapture(pointerId); } catch (_) {}
          const nextIds = Array.from(listEl.querySelectorAll(".local-term-item")).map((el) => el.dataset.sessionId || "").filter(Boolean);
          localDraggingTerminalId = "";
          const changed = nextIds.length === initialIds.length && nextIds.some((id, i) => id !== initialIds[i]);
          if (changed) {
            void reorderLocalTerminalSessions(nextIds);
          } else if (currentSnapshot) {
            renderLocalTerminalsCard(currentSnapshot);
          }
        };

        document.addEventListener("selectstart", onSelectStart);
        window.addEventListener("pointermove", onMove, { passive: false });
        window.addEventListener("pointerup", finish);
        window.addEventListener("pointercancel", finish);
      });
    }

    const main = document.createElement("div");
    main.className = "active-pf-meta";
    const titleRow = document.createElement("div");
    titleRow.className = "utility-title-row";
    const nameEl = document.createElement("span");
    nameEl.className = "switch-title";
    const defaultShellLbl = isDarwinLocal ? "Zsh" : isLinuxLocal ? "Bash" : "PowerShell";
    const defaultPrivPrefix = isUnixLocal ? "root:" : "管理员:";
    const displayTitle = ts.title || (ts.elevated ? `${defaultPrivPrefix}${ts.shellLabel || defaultShellLbl}` : (ts.shellLabel || defaultShellLbl));
    nameEl.textContent = displayTitle;
    nameEl.title = "双击重命名，同步至控制端";
    nameEl.style.cursor = "text";
    nameEl.addEventListener("dblclick", (ev) => {
      ev.stopPropagation();
      if (localRenamingTerminalId === ts.sessionId) return;
      localRenamingTerminalId = ts.sessionId;
      const input = document.createElement("input");
      input.type = "text";
      input.className = "input input-sm";
      input.value = ts.title || displayTitle;
      input.maxLength = 96;
      input.style.cssText = "height:24px;min-width:140px;max-width:320px;padding:0 6px;font-size:12.5px;";
      let done = false;
      const finish = (commit) => {
        if (done) return;
        done = true;
        const nextVal = input.value.trim();
        localRenamingTerminalId = "";
        if (commit && nextVal !== (ts.title || "")) {
          void renameLocalTerminalSession(ts.sessionId, nextVal);
        } else if (currentSnapshot) {
          renderLocalTerminalsCard(currentSnapshot);
        }
      };
      input.addEventListener("keydown", (kev) => {
        if (kev.key === "Enter") {
          kev.preventDefault();
          finish(true);
        } else if (kev.key === "Escape") {
          kev.preventDefault();
          finish(false);
        }
      });
      input.addEventListener("blur", () => finish(true));
      titleRow.replaceChild(input, nameEl);
      input.focus();
      input.select();
    });
    titleRow.appendChild(nameEl);

    const stateTag = document.createElement("span");
    stateTag.className = `tag ${ts.attachedCount > 0 ? "tag-success" : ""}`;
    stateTag.textContent = ts.attachedCount > 0 ? "使用中" : "后台运行";
    titleRow.appendChild(stateTag);

    if (ts.elevated) {
      const admTag = document.createElement("span");
      admTag.className = "tag tag-info";
      admTag.textContent = isUnixLocal ? "root" : "管理员";
      titleRow.appendChild(admTag);
    }

    const sub = document.createElement("div");
    sub.className = "switch-sub";
    const parts = [];
    if (ts.ownerName) parts.push(`创建端：${ts.ownerName}`);
    if (ts.username) parts.push(`用户：${ts.username}`);
    if (ts.pid) parts.push(`PID ${ts.pid}`);
    if (ts.createdAtMs) parts.push(`已运行 ${formatTerminalElapsed(ts.createdAtMs)}`);
    sub.textContent = parts.join(" · ");

    main.appendChild(titleRow);
    main.appendChild(sub);

    const actions = document.createElement("div");
    actions.className = "btn-row";
    const openBtn = document.createElement("button");
    openBtn.type = "button";
    openBtn.className = "btn btn-xs btn-outline";
    openBtn.title = "在 LDQ 本机终端窗口中打开（若已打开则聚焦并切换标签页）";
    openBtn.textContent = "在本机打开";
    openBtn.onclick = () => void openLocalTerminalSession(ts.sessionId, displayTitle);
    actions.appendChild(openBtn);

    const hostOpenBtn = document.createElement("button");
    hostOpenBtn.type = "button";
    hostOpenBtn.className = "btn btn-xs btn-outline";
    hostOpenBtn.title = isDarwinLocal
      ? "备选：在 macOS Terminal.app 中接管"
      : isLinuxLocal
        ? "备选：在系统终端中接管"
        : "备选：在 Windows Terminal 中接管";
    hostOpenBtn.textContent = isDarwinLocal ? "终端App" : isLinuxLocal ? "系统终端" : "WT 打开";
    hostOpenBtn.onclick = () => void openLocalTerminalSessionInHost(ts.sessionId, displayTitle);
    actions.appendChild(hostOpenBtn);

    const killBtn = document.createElement("button");
    killBtn.type = "button";
    killBtn.className = "btn btn-xs btn-danger-outline";
    const killing = localKillingTerminalId === ts.sessionId || localKillingTerminalId === "__ALL__";
    killBtn.disabled = Boolean(localKillingTerminalId);
    killBtn.textContent = killing ? "结束中..." : "结束";
    killBtn.onclick = () => void killLocalTerminalSession(ts.sessionId);
    actions.appendChild(killBtn);

    row.appendChild(main);
    row.appendChild(actions);
    listEl.appendChild(row);
  });
}

async function handleKickControlledSession(profileId, sessionId, panelPrefix = "dd") {
  if (!profileId || kickingSessionId) return;
  kickingSessionId = sessionId || "__ALL__";
  renderControlledStatusPanel(profileId, panelPrefix);
  try {
    const res = await appApi().KickRemoteHostSession(profileId, sessionId || "");
    if (res?.snapshot) {
      currentClientSnap = res.snapshot;
      renderRemoteClientUI(res.snapshot);
    } else {
      renderControlledStatusPanel(profileId, panelPrefix);
    }
    const count = Number(res?.kickedCount) || 0;
    showToast(count > 0 ? `已断开 ${count} 个远控会话` : "目标远控会话已结束");
  } catch (err) {
    showToast(`断开远控失败：${err?.message || err}`, true);
  } finally {
    kickingSessionId = "";
    renderControlledStatusPanel(profileId, panelPrefix);
  }
}

function getControlledPanelDom(prefix = "dd") {
  const p = prefix === "re" ? "re" : "dd";
  return {
    prefix: p,
    panel: document.getElementById(`${p}ControlledPanel`),
    summaryEl: document.getElementById(`${p}ControlledSummary`),
    arrowEl: document.getElementById(`${p}ControlledArrow`),
    listEl: document.getElementById(`${p}ControlledList`),
    kickAllBtn: document.getElementById(`${p}KickAllBtn`),
    expanded: p === "dd" ? ddControlledExpanded : reControlledExpanded,
  };
}

function renderControlledStatusPanel(profileId, panelPrefix = "dd") {
  const { prefix, panel, summaryEl, arrowEl, listEl, kickAllBtn, expanded } = getControlledPanelDom(panelPrefix);
  if (!panel || !summaryEl || !arrowEl || !listEl || !kickAllBtn) return;

  const st = profileId ? currentClientSnap?.hostStatuses?.[profileId] : null;
  const isActiveHost = Boolean(findActiveSessionByProfileId(profileId));
  const controlDenied = isProfileControlDenied(null, st, isActiveHost);
  const isOnline = Boolean(st?.online) || isActiveHost;
  const ctrls = isOnline
    ? visibleControllersForHost(st?.activeControllers, currentClientSnap?.localFingerprint || "", isActiveHost)
    : [];
  if (!profileId || ctrls.length === 0) {
    panel.classList.add("hidden");
    stopControlledElapsedTimer();
    return;
  }

  panel.classList.remove("hidden");
  summaryEl.textContent = `当前有 ${ctrls.length} 台设备正在控制此设备`;
  arrowEl.classList.toggle("is-collapsed", !expanded);
  listEl.classList.toggle("hidden", !expanded);
  kickAllBtn.disabled = Boolean(kickingSessionId) || controlDenied;
  kickAllBtn.textContent = kickingSessionId === "__ALL__" ? "断开中..." : "断开全部";
  kickAllBtn.onclick = () => {
    if (controlDenied) {
      showToast("对方未允许你控制此设备", true);
      return;
    }
    handleKickControlledSession(profileId, "", prefix);
  };

  if (!expanded) {
    stopControlledElapsedTimer();
    return;
  }

  const localFp = currentClientSnap?.localFingerprint || "";
  const now = Date.now();
  listEl.innerHTML = "";
  ctrls.forEach((ctrl) => {
    const kickingThis = kickingSessionId === ctrl.sessionId || kickingSessionId === "__ALL__";
    const row = buildControllerRowElement(ctrl, {
      localFp,
      now,
      kicking: kickingThis,
      disabled: Boolean(kickingSessionId) || controlDenied,
      kickBtnClass: "btn btn-xs btn-outline",
      onKick: () => {
        if (controlDenied) {
          showToast("对方未允许你控制此设备", true);
          return;
        }
        handleKickControlledSession(profileId, ctrl.sessionId || "", prefix);
      },
    });
    listEl.appendChild(row);
  });

  syncControlledElapsedTimer();
}

function controlledStatusSvgIcon(size = 12, color = "#38bdf8") {
  return `<svg viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="${color}" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M 7 13 H 17 A 2.4 2.4 0 0 1 19.4 15.4 V 18 A 2.4 2.4 0 0 1 17 20.4 H 7 A 2.4 2.4 0 0 1 4.6 18 V 15.4 A 2.4 2.4 0 0 1 7 13 Z"/><path d="M 8.7 8.7 A 4.6 4.6 0 0 1 15.3 8.7"/><path d="M 5.9 5.9 A 8.6 8.6 0 0 1 18.1 5.9"/><path d="M 7.4 16.7 A 1.1 1.1 0 1 0 9.5 16.7 A 1.1 1.1 0 1 0 7.4 16.7 Z" fill="${color}" stroke="none"/></svg>`;
}

function findRemoteProfileById(profileId) {
  if (!profileId || !Array.isArray(currentClientSnap?.profiles)) return null;
  return currentClientSnap.profiles.find((item) => item?.id === profileId) || null;
}

function canOpenStandaloneFileTransferForProfile(p) {
  if (!p || p.transportMode === "DIRECT_TCP") return false;
  const hasRelay = Boolean((p.tunnelServer || "").trim()) || (Array.isArray(p.relayServers) && p.relayServers.length > 0);
  return hasRelay && Boolean((p.tunnelToken || "").trim());
}

function normalizeAndroidResModeJS(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (s === "1280" || s === "720" || s === "720p") return "1280";
  if (s === "1920" || s === "1080" || s === "1080p") return "1920";
  if (s === "2560" || s === "2k" || s === "1440p") return "2560";
  if (s === "native") return "native";
  return "auto";
}

function align16AndroidDim(v) {
  const safe = Math.max(240, Math.round(Number(v) || 240));
  return Math.max(256, Math.floor((safe + 8) / 16) * 16);
}

function alignEvenAndroidDim(v) {
  const safe = Math.max(256, Math.round(Number(v) || 256));
  return Math.max(256, safe & ~1);
}

function computeAndroidTierDimensionsJS(screenW, screenH, mode) {
  const norm = normalizeAndroidResModeJS(mode);
  if (norm === "auto") return { w: 0, h: 0 };
  if (!(screenW > 0 && screenH > 0)) {
    if (norm === "1280") return { w: 1280, h: 720 };
    if (norm === "1920") return { w: 1920, h: 1080 };
    if (norm === "2560") return { w: 2560, h: 1440 };
    if (norm === "native") return { w: 3840, h: 2160 };
    return { w: 0, h: 0 };
  }
  const rawW = Math.max(240, Math.round(screenW));
  const rawH = Math.max(240, Math.round(screenH));
  if (norm === "native") {
    return { w: alignEvenAndroidDim(rawW), h: alignEvenAndroidDim(rawH) };
  }
  const portrait = rawH >= rawW;
  const physShort = Math.min(rawW, rawH);
  const physLong = Math.max(rawW, rawH);
  const tierLong = norm === "1280" ? 1280 : norm === "2560" ? 2560 : 1920;
  const effLong = Math.max(Math.min(480, physLong), Math.min(physLong, tierLong));
  if (effLong >= physLong) {
    return { w: alignEvenAndroidDim(rawW), h: alignEvenAndroidDim(rawH) };
  }
  const scaledLong = Math.max(256, Math.round(effLong / 2) * 2);
  const scaledShort = Math.max(256, Math.round((physShort * scaledLong) / physLong / 2) * 2);
  return portrait ? { w: scaledShort, h: scaledLong } : { w: scaledLong, h: scaledShort };
}

function resolveEffectiveAndroidOptionModeJS(storedMode, screenW, screenH) {
  const norm = normalizeAndroidResModeJS(storedMode);
  if (norm !== "1280" && norm !== "1920" && norm !== "2560") return norm;
  if (!(screenW > 0 && screenH > 0)) return norm;
  const physLong = Math.max(screenW, screenH);
  const tierLong = norm === "1280" ? 1280 : norm === "2560" ? 2560 : 1920;
  return physLong <= tierLong ? "native" : norm;
}

function buildAndroidResolutionOptionsJS(screenW, screenH) {
  const hasKnown = screenW > 0 && screenH > 0;
  const physLong = hasKnown ? Math.max(screenW, screenH) : 0;
  const opts = [{ mode: "auto", label: "自动", w: 0, h: 0 }];
  for (const [modeKey, tierLong] of [["1280", 1280], ["1920", 1920], ["2560", 2560]]) {
    if (hasKnown && physLong <= tierLong) continue;
    const dims = computeAndroidTierDimensionsJS(screenW, screenH, modeKey);
    opts.push({
      mode: modeKey,
      label: hasKnown ? `${dims.w}×${dims.h}` : `短边×${tierLong}`,
      w: dims.w,
      h: dims.h,
    });
  }
  const nat = computeAndroidTierDimensionsJS(screenW, screenH, "native");
  opts.push({
    mode: "native",
    label: hasKnown ? `${nat.w}×${nat.h} 原生` : "手机原生分辨率",
    w: hasKnown ? nat.w : 0,
    h: hasKnown ? nat.h : 0,
  });
  return opts;
}

function formatDetailResolutionAndFps(p, st = null) {
  const isStream = p?.sessionProtocol === "DIRECT_STREAM";
  const hostOS = resolveProfileHostOS(p, st);
  const fps = Number(p?.streamFps) || 60;
  if (hostOS === "android") {
    const sw = Number(st?.screenWidth || p?.hostScreenWidth) || 0;
    const sh = Number(st?.screenHeight || p?.hostScreenHeight) || 0;
    const effMode = resolveEffectiveAndroidOptionModeJS(p?.androidResolutionMode, sw, sh);
    let resText = "自动";
    if (effMode === "native") {
      if (sw > 0 && sh > 0) {
        const nat = computeAndroidTierDimensionsJS(sw, sh, "native");
        resText = `${nat.w}×${nat.h} (原生)`;
      } else {
        resText = "手机原生分辨率";
      }
    } else if (effMode !== "auto") {
      if (sw > 0 && sh > 0) {
        const dims = computeAndroidTierDimensionsJS(sw, sh, effMode);
        resText = `${dims.w}×${dims.h}`;
      } else {
        resText = `短边×${effMode}`;
      }
    }
    return `${resText} · ${fps}fps`;
  }
  const w = Number(p?.width) || 0;
  const h = Number(p?.height) || 0;
  const autoResLabel = p?.fullscreen === false ? "跟随窗口" : "跟随本机显示器";
  const resText = w > 0 && h > 0 ? `${w}×${h}` : autoResLabel;
  if (isStream) {
    return `${resText} · ${fps}fps`;
  }
  return resText;
}

function formatDetailTransportLabel(p, st) {
  const proto = protocolBadgeLabel(p?.sessionProtocol);
  const transport = resolveDeviceTransportLabel(p, st);
  return `${proto} · ${transport}`;
}

function applyDetailHeroStatusBadge(el, p, st, isActiveHost, sess, isProbing = false) {
  if (!el) return;
  el.className = "dd-hero-status";
  const isOnline = isActiveHost || Boolean(st?.online);
  const isOffline = Boolean(st?.probed || isActiveHost) && !isOnline;
  const isPaired = p?.transportMode !== "DIRECT_TCP" && Boolean((p?.peerCertFingerprint || "").trim());
  const hasManualTunnel = p?.transportMode !== "DIRECT_TCP" && Boolean((p?.tunnelToken || "").trim());
  const ctrls = isOnline
    ? visibleControllersForHost(st?.activeControllers, currentClientSnap?.localFingerprint || "", isActiveHost)
    : [];
  if (isActiveHost && sess?.connecting) {
    el.classList.add("is-reconnecting");
    el.innerHTML = `<span class="dot dot-warn"></span><span>正在重连…</span>`;
    return;
  }
  if (isActiveHost && sess?.hostUpdating) {
    el.classList.add("is-reconnecting");
    el.innerHTML = `<span class="dot dot-warn"></span><span>更新重连中…</span>`;
    return;
  }
  if (ctrls.length > 0) {
    const badgeText = formatControlledBadge(ctrls, currentClientSnap?.localFingerprint || "");
    const label = badgeText === "本机远控中"
      ? "本机远控中"
      : (ctrls.length > 1 ? `被控中 (${ctrls.length})` : "被控中");
    el.classList.add("is-controlled");
    el.innerHTML = `${controlledStatusSvgIcon(12, "#38bdf8")}<span>${label}</span>`;
    return;
  }
  if (isActiveHost) {
    el.innerHTML = `<span class="dot dot-success"></span><span>连接中</span>`;
    return;
  }
  if (isOnline && st?.controlDenied) {
    const ms = Number(st?.latencyMs) || 0;
    const label = ms > 0 ? `未允许控制 · ${ms}ms` : "未允许控制";
    el.classList.add("is-denied");
    el.innerHTML = `<span class="dot dot-danger"></span><span>${label}</span>`;
    return;
  }
  if (isOnline) {
    const ms = Number(st?.latencyMs) || 0;
    const label = ms > 0 ? `在线 · ${ms}ms` : "在线";
    el.innerHTML = `<span class="dot dot-success"></span><span>${label}</span>`;
    return;
  }
  if (isProbing) {
    el.classList.add("is-reconnecting");
    el.innerHTML = `<span class="dot dot-warn"></span><span>检测中…</span>`;
    return;
  }
  if (isOffline) {
    el.classList.add("is-offline");
    el.innerHTML = `<span class="dot dot-muted"></span><span>离线</span>`;
    return;
  }
  if (p?.transportMode === "DIRECT_TCP") {
    el.innerHTML = `<span class="dot dot-warn"></span><span>RDP 直连</span>`;
    return;
  }
  if (isPaired) {
    el.innerHTML = `<span class="dot dot-success"></span><span>已配对</span>`;
    return;
  }
  if (hasManualTunnel) {
    el.innerHTML = `<span class="dot dot-warn"></span><span>手动隧道</span>`;
    return;
  }
  el.classList.add("is-offline");
  el.innerHTML = `<span class="dot dot-muted"></span><span>待配对</span>`;
}

function isAuthCanceledError(err) {
  return String(err?.message || err || "").includes("AUTH_CANCELED");
}

async function launchOrFocusRemoteProfile(p, opts = {}) {
  if (!p?.id) return;
  const activeSess = findActiveSessionByProfileId(p.id);
  const isActiveHost = Boolean(activeSess);
  const isStream = p.sessionProtocol === "DIRECT_STREAM";
  const st = currentClientSnap?.hostStatuses?.[p.id];
  if (isProfileControlDenied(p, st, isActiveHost)) {
    showToast("对方未允许你控制此设备", true);
    return;
  }

  const runAction = async () => {
    opts.onBusyChange?.(true);
    try {
      if (opts.preferReopenIfRunning && isActiveHost && activeSess?.rdpRunning) {
        if (activeSess.usingBuiltIn && appApi().FocusRemoteHost) {
          const focused = await appApi().FocusRemoteHost(p.id);
          if (focused) {
            showToast(`已切换到 ${p.name || "远端主机"} 窗口`);
            opts.onSuccess?.();
            return;
          }
        }
        const next = appApi().ReopenRemoteHostWindow
          ? await appApi().ReopenRemoteHostWindow(p.id)
          : await appApi().ReopenRemoteRDPWindow();
        showToast("已恢复远程桌面窗口");
        if (next) {
          currentClientSnap = next;
          renderRemoteClientUI(next);
        }
        opts.onSuccess?.();
        return;
      }
      const next = await appApi().ConnectRemoteHost(p.id);
      showToast(isStream ? `已连接 ${p.name || "远端主机"} 并启动低延迟串流` : `已连接 ${p.name || "远端主机"} 并启动 Windows RDP`);
      if (next) {
        currentClientSnap = next;
        renderRemoteClientUI(next);
      }
      opts.onSuccess?.();
    } catch (err) {
      if (!isAuthCanceledError(err)) {
        showToast(`连接失败：${err?.message || err}`, true);
      }
    } finally {
      opts.onBusyChange?.(false);
    }
  };

  if (opts.preferReopenIfRunning && isActiveHost && activeSess?.rdpRunning) {
    await runAction();
    return;
  }
  const external = isActiveHost
    ? []
    : findExternalControllers(st?.activeControllers, currentClientSnap?.localFingerprint || "");
  if (external.length > 0) {
    openTakeoverConfirmModal(external, runAction);
    return;
  }
  await runAction();
}

function resetDeviceDetailDeleteArm() {
  if (ddDeleteArmTimer) {
    clearTimeout(ddDeleteArmTimer);
    ddDeleteArmTimer = null;
  }
  ddDeleteArmed = false;
  const delBtn = document.getElementById("ddDeleteBtn");
  if (delBtn) {
    delBtn.classList.remove("is-armed");
    delBtn.textContent = "删除";
  }
}

async function triggerDetailCardProbe(profileId, seq) {
  const api = appApi();
  if (!api || !profileId) return;
  try {
    const next = api.ProbeRemoteHost
      ? await api.ProbeRemoteHost(profileId)
      : (api.ProbeRemoteHosts ? await api.ProbeRemoteHosts() : null);
    if (seq !== ddDetailProbeSeq || detailCardProfileId !== profileId) return;
    ddDetailProbeInFlight = false;
    if (next) {
      currentClientSnap = next;
      renderRemoteClientUI(next);
    } else {
      renderDeviceDetailCard();
    }
  } catch {
    if (seq !== ddDetailProbeSeq || detailCardProfileId !== profileId) return;
    ddDetailProbeInFlight = false;
    renderDeviceDetailCard();
  }
}

function openDeviceDetailCardModal(profile) {
  if (!profile?.id) return;
  detailCardProfileId = profile.id;
  ddControlledExpanded = true;
  ddFileConnecting = false;
  ddDetailProbeSeq += 1;
  ddDetailProbeInFlight = true;
  kickingSessionId = "";
  resetDeviceDetailDeleteArm();
  renderDeviceDetailCard();
  document.getElementById("deviceDetailModal")?.classList.remove("hidden");
  document.getElementById("ddTilesRow")?.scrollTo(0, 0);
  void triggerDetailCardProbe(profile.id, ddDetailProbeSeq);
}

function closeDeviceDetailCardModal() {
  if (ddFileConnecting) return;
  detailCardProfileId = "";
  ddDetailProbeSeq += 1;
  ddDetailProbeInFlight = false;
  kickingSessionId = "";
  resetDeviceDetailDeleteArm();
  stopControlledElapsedTimer();
  document.getElementById("ddFileStatusBanner")?.classList.add("hidden");
  document.getElementById("deviceDetailModal")?.classList.add("hidden");
}

function renderDeviceDetailCard() {
  const modal = document.getElementById("deviceDetailModal");
  const card = modal?.querySelector(".device-detail-modal-card");
  const p = findRemoteProfileById(detailCardProfileId);
  if (!modal || !card || !p) {
    if (detailCardProfileId) closeDeviceDetailCardModal();
    return;
  }

  const sess = findActiveSessionByProfileId(p.id) || {};
  const isActiveHost = Boolean(sess.active && sess.profileId === p.id);
  const isConnecting = isProfileConnecting(p.id);
  const st = currentClientSnap?.hostStatuses?.[p.id];
  const controlDenied = isProfileControlDenied(p, st, isActiveHost);
  const isOnline = isActiveHost || Boolean(st?.online);
  const isOffline = Boolean(st?.probed || isActiveHost) && !isOnline;
  const isProbingNow = ddDetailProbeInFlight && !isActiveHost;
  const heroEnabled = (isActiveHost || isOnline) && !controlDenied;
  const wallpapers = currentClientSnap?.wallpapers || {};

  card.classList.toggle("is-offline", isOffline);

  const heroTrigger = document.getElementById("ddHeroTrigger");
  const heroBgImg = document.getElementById("ddHeroBgImg");
  const heroImg = document.getElementById("ddHeroImg");
  const osBadge = document.getElementById("ddOsBadge");
  const nameEl = document.getElementById("ddName");
  const statusEl = document.getElementById("ddStatusPill");
  const connectText = document.getElementById("ddConnectText");
  const connectChevron = heroTrigger?.querySelector(".dd-hero-connect-chevron");

  const effHostOS = resolveProfileHostOS(p, st);
  const isHeadless = isProfileHeadless(p, st);
  const idleTerminalAllowedEarly = isProfileIdleTerminalAllowed(p, st, isActiveHost);
  const termWindowOpenEarly = isTerminalWindowOpenForProfile(p.id);
  const effectiveHeroEnabled = isHeadless
    ? (termWindowOpenEarly || (heroEnabled && idleTerminalAllowedEarly && canOpenStandaloneFileTransferForProfile(p)))
    : heroEnabled;
  if (heroTrigger && heroImg) {
    heroTrigger.classList.toggle("is-headless", isHeadless);
    applyWallpaperThumbnailMedia(
      heroTrigger,
      heroImg,
      heroBgImg,
      isHeadless ? "" : wallpapers[p.id],
      isHeadless ? DEFAULT_HEADLESS_WALLPAPER_URL : DEFAULT_WIN_WALLPAPER_URL
    );
  }
  if (osBadge) {
    osBadge.innerHTML = hostOsSvgIcon(effHostOS, 11);
    osBadge.classList.toggle("is-mac", effHostOS === "darwin");
    osBadge.classList.toggle("is-android", effHostOS === "android");
    osBadge.classList.toggle("is-linux", effHostOS === "linux");
  }
  if (nameEl) nameEl.textContent = p.name || p.tunnelRoom || hostOsDisplayName(effHostOS);
  applyDetailHeroStatusBadge(statusEl, p, st, isActiveHost, sess, isProbingNow);

  if (heroTrigger) {
    heroTrigger.classList.toggle("is-busy", isConnecting);
    heroTrigger.classList.toggle("is-disabled", !isConnecting && !effectiveHeroEnabled);
    heroTrigger.setAttribute("aria-disabled", String(!effectiveHeroEnabled));
  }
  if (connectText) {
    if (isConnecting) {
      connectText.textContent = "连接中...";
    } else if (isHeadless) {
      if (termWindowOpenEarly) {
        connectText.textContent = "回到远程终端";
      } else if (controlDenied) {
        connectText.textContent = "对方未允许控制";
      } else if (isOnline && idleTerminalAllowedEarly) {
        connectText.textContent = "打开远程终端";
      } else if (isOnline) {
        connectText.textContent = "无桌面模式（终端未开启）";
      } else if (isProbingNow) {
        connectText.textContent = "正在检测…";
      } else {
        connectText.textContent = "设备离线";
      }
    } else if (isActiveHost && sess.rdpRunning) {
      connectText.textContent = "回到远程桌面";
    } else if (isActiveHost) {
      connectText.textContent = "重新连接";
    } else if (controlDenied) {
      connectText.textContent = "对方未允许控制";
    } else if (isOnline) {
      connectText.textContent = "进入桌面";
    } else if (isProbingNow) {
      connectText.textContent = "正在检测…";
    } else {
      connectText.textContent = "设备离线";
    }
  }
  if (connectChevron) {
    connectChevron.classList.toggle("hidden", isConnecting || !effectiveHeroEnabled);
  }

  renderControlledStatusPanel(p.id, "dd");

  const resLabel = document.getElementById("ddResLabel");
  const resVal = document.getElementById("ddResValue");
  const connVal = document.getElementById("ddConnValue");
  const resRow = resLabel?.closest(".dd-summary-row");
  if (resRow) resRow.classList.toggle("hidden", isHeadless);
  if (resLabel) resLabel.textContent = p.sessionProtocol === "DIRECT_STREAM" ? "显示参数" : "目标分辨率";
  if (resVal) resVal.textContent = formatDetailResolutionAndFps(p, st);
  if (connVal) connVal.textContent = isHeadless ? `无桌面 · ${resolveDeviceTransportLabel(p, st, isOnline)}` : formatDetailTransportLabel(p, st);

  const permGroup = document.getElementById("ddPermGroup");
  const allowCtrlToggle = document.getElementById("ddAllowControlToggle");
  const allowIdleWrap = document.getElementById("ddAllowIdleAccessWrap");
  const allowIdleToggle = document.getElementById("ddAllowIdleAccessToggle");
  const allowIdleTermToggle = document.getElementById("ddAllowIdleTerminalToggle");
  const { matchedByProfileId } = computeUnifiedClientMatches(
    currentClientSnap?.profiles || [],
    currentSnapshot?.authorizedClients || []
  );
  const matchedAuth = matchedByProfileId.get(p.id) || null;
  if (permGroup && allowCtrlToggle) {
    permGroup.classList.toggle("hidden", !matchedAuth);
    if (matchedAuth) {
      const ctrlAllowed = !matchedAuth.controlDenied;
      allowCtrlToggle.checked = ctrlAllowed;
      allowCtrlToggle.disabled = isConnecting || ddFileConnecting;
      allowCtrlToggle.onchange = (ev) => setPeerControlAllowed(matchedAuth.fingerprint, Boolean(ev.target.checked), allowCtrlToggle);
      if (allowIdleWrap && allowIdleToggle) {
        allowIdleWrap.classList.toggle("hidden", !ctrlAllowed);
        if (ctrlAllowed) {
          allowIdleToggle.checked = !matchedAuth.idleAccessDenied;
          allowIdleToggle.disabled = isConnecting || ddFileConnecting;
          allowIdleToggle.onchange = (ev) => setPeerIdleAccessAllowed(matchedAuth.fingerprint, Boolean(ev.target.checked), allowIdleToggle);
          if (allowIdleTermToggle) {
            allowIdleTermToggle.checked = Boolean(matchedAuth.idleTerminalAllowed);
            allowIdleTermToggle.disabled = isConnecting || ddFileConnecting;
            allowIdleTermToggle.onchange = (ev) => setPeerIdleTerminalAllowed(matchedAuth.fingerprint, Boolean(ev.target.checked), allowIdleTermToggle);
          }
        } else {
          allowIdleToggle.checked = false;
          allowIdleToggle.onchange = null;
          if (allowIdleTermToggle) {
            allowIdleTermToggle.checked = false;
            allowIdleTermToggle.onchange = null;
          }
        }
      }
    } else {
      allowCtrlToggle.onchange = null;
      if (allowIdleWrap && allowIdleToggle) {
        allowIdleWrap.classList.add("hidden");
        allowIdleToggle.checked = false;
        allowIdleToggle.onchange = null;
      }
      if (allowIdleTermToggle) {
        allowIdleTermToggle.checked = false;
        allowIdleTermToggle.onchange = null;
      }
    }
  }

  const controlledFilePeer = findActiveControlledFilePeerForProfile(p, matchedAuth);
  const hasControlledFilePeer = Boolean(controlledFilePeer);
  const idleAccessDenied = isProfileIdleAccessDenied(p, st, isActiveHost);
  const idleTerminalAllowed = isProfileIdleTerminalAllowed(p, st, isActiveHost);
  const isWinTarget = isTerminalSupportedTargetProfile(p, st);
  const canFileBase = canOpenStandaloneFileTransferForProfile(p);
  const canFile = hasControlledFilePeer || (heroEnabled && canFileBase && !controlDenied && !idleAccessDenied);
  const canTerminal = heroEnabled && canFileBase && isWinTarget && !controlDenied && idleTerminalAllowed;
  const termWindowOpen = isTerminalWindowOpenForProfile(p.id);
  const termDot = document.getElementById("ddTerminalDot");
  if (termDot) {
    termDot.classList.toggle("hidden", !termWindowOpen);
  }
  const pfEntry = findStandalonePortForward(p.id);
  const pfDot = document.getElementById("ddPortForwardDot");
  if (pfDot) {
    pfDot.classList.toggle("hidden", !pfEntry);
  }
  const dmEntries = findStandaloneMountsByProfile(p.id);
  const dmActiveCount = dmEntries.filter((m) => m.mounted || m.connecting).length;
  const dmDot = document.getElementById("ddDiskMountDot");
  if (dmDot) {
    dmDot.classList.toggle("hidden", dmActiveCount === 0);
  }
  document.querySelectorAll("#ddTilesRow .dd-tile").forEach((tileBtn) => {
    const kind = tileBtn.dataset.tile;
    const hideForHeadless = isHeadless && (kind === "DISPLAY" || kind === "INPUT" || kind === "AUDIO");
    tileBtn.classList.toggle("hidden", hideForHeadless);
    if (kind === "TERMINAL") {
      tileBtn.disabled = (!canTerminal && !termWindowOpen) || ddFileConnecting || isConnecting;
      if (termWindowOpen) {
        tileBtn.title = "回到终端窗口";
      } else if (!isWinTarget) {
        tileBtn.title = "远程终端当前仅支持 Windows、macOS 和 Linux 被控端";
      } else if (!canFileBase) {
        tileBtn.title = "IP 直连模式不支持远程终端";
      } else if (controlDenied) {
        tileBtn.title = "对方未允许控制，无法打开终端";
      } else if (!idleTerminalAllowed) {
        tileBtn.title = "对方未开启“允许未远控本机时使用终端”";
      } else if (!heroEnabled) {
        tileBtn.title = isProbingNow ? "正在检测在线状态" : "设备离线，无法打开终端";
      } else {
        tileBtn.title = "打开终端命令行界面";
      }
    } else if (kind === "FILE_TRANSFER") {
      tileBtn.disabled = !canFile || ddFileConnecting || isConnecting;
      if (hasControlledFilePeer) {
        tileBtn.title = "打开双向文件传输";
      } else if (!canFileBase) {
        tileBtn.title = "IP 直连模式不支持文件传输";
      } else if (controlDenied) {
        tileBtn.title = "对方未允许控制，无法打开文件传输";
      } else if (idleAccessDenied) {
        tileBtn.title = "对方未开启“允许未远控本机时查看文件或转发端口”";
      } else if (!heroEnabled) {
        tileBtn.title = isProbingNow ? "正在检测在线状态" : "设备离线，无法打开文件传输";
      } else {
        tileBtn.title = "打开双向文件传输";
      }
    } else if (kind === "PORT_FORWARD") {
      tileBtn.disabled = ddFileConnecting;
      if (pfEntry) {
        tileBtn.title = "TCP 端口映射独立运行中 · 点击管理规则或断开";
      } else if (!canFileBase) {
        tileBtn.title = "IP 直连模式暂不支持 TCP 端口映射";
      } else {
        tileBtn.title = "配置或独立开启 TCP 端口映射";
      }
    } else if (kind === "DISK_MOUNT") {
      tileBtn.disabled = ddFileConnecting;
      if (dmActiveCount > 0) {
        tileBtn.title = `磁盘挂载运行中（${dmActiveCount} 项）· 点击管理配置或卸载`;
      } else if (!canFileBase) {
        tileBtn.title = "IP 直连模式暂不支持远程磁盘挂载";
      } else {
        tileBtn.title = "配置或开启远程磁盘挂载（与 ldq mount 同步）";
      }
    } else {
      tileBtn.disabled = ddFileConnecting;
      tileBtn.title = "";
    }
  });

  const fileBanner = document.getElementById("ddFileStatusBanner");
  if (fileBanner) fileBanner.classList.toggle("hidden", !ddFileConnecting);

  const delBtn = document.getElementById("ddDeleteBtn");
  const closeBtn = document.getElementById("ddCloseBtn");
  if (delBtn) delBtn.disabled = ddFileConnecting || isConnecting;
  if (closeBtn) closeBtn.disabled = ddFileConnecting;
}

async function openDeviceTerminalFromCard() {
  const p = findRemoteProfileById(detailCardProfileId);
  if (!p || ddFileConnecting || isProfileConnecting(p.id)) return;
  const activeSess = findActiveSessionByProfileId(p.id);
  const isActiveHost = Boolean(activeSess);
  const st = currentClientSnap?.hostStatuses?.[p.id];
  if (!isTerminalWindowOpenForProfile(p.id)) {
    if (!isTerminalSupportedTargetProfile(p, st)) {
      showToast("远程终端当前仅支持 Windows、macOS 和 Linux 被控端", true);
      return;
    }
    if (isProfileControlDenied(p, st, isActiveHost)) {
      showToast("对方未允许你控制此设备", true);
      return;
    }
    if (!isProfileIdleTerminalAllowed(p, st, isActiveHost)) {
      showToast("对方未开启“允许未远控本机时使用终端”", true);
      return;
    }
    if (!canOpenStandaloneFileTransferForProfile(p)) {
      showToast("IP 直连模式不支持远程终端，请先切换为 P2P 或中继模式", true);
      return;
    }
  }

  ddFileConnecting = true;
  renderDeviceDetailCard();
  try {
    await appApi().OpenRemoteTerminalWindow(p.id);
    ddFileConnecting = false;
    closeDeviceDetailCardModal();
  } catch (err) {
    ddFileConnecting = false;
    renderDeviceDetailCard();
    if (!isAuthCanceledError(err)) {
      showToast(`打开终端失败：${err?.message || err}`, true);
    }
  }
}

async function openDeviceFileTransferFromCard() {
  const p = findRemoteProfileById(detailCardProfileId);
  if (!p || ddFileConnecting || isProfileConnecting(p.id)) return;
  const activeSess = findActiveSessionByProfileId(p.id);
  const isActiveHost = Boolean(activeSess);
  const controlledFilePeer = findActiveControlledFilePeerForProfile(p);
  const st = currentClientSnap?.hostStatuses?.[p.id];
  if (!controlledFilePeer) {
    if (isProfileControlDenied(p, st, isActiveHost)) {
      showToast("对方未允许你控制此设备", true);
      return;
    }
    if (isProfileIdleAccessDenied(p, st, isActiveHost)) {
      showToast("对方未开启“允许未远控本机时查看文件或转发端口”", true);
      return;
    }
    if (!canOpenStandaloneFileTransferForProfile(p)) {
      showToast("IP 直连模式不支持文件传输，请先切换为 P2P 或中继模式", true);
      return;
    }
  }

  ddFileConnecting = true;
  renderDeviceDetailCard();
  try {
    const peerId = await appApi().ConnectRemoteFileTransfer(p.id);
    ddFileConnecting = false;
    closeDeviceDetailCardModal();
    await handleOpenFileTransferEvent(peerId);
  } catch (err) {
    ddFileConnecting = false;
    renderDeviceDetailCard();
    if (!isAuthCanceledError(err)) {
      showToast(`打开文件传输失败：${err?.message || err}`, true);
    }
  }
}

function protocolBadgeLabel(proto) {
  return proto === "DIRECT_STREAM" ? "串流" : "RDP";
}

function resolveDeviceTransportLabel(profile, status, explicitOnline = null) {
  const isStream = profile?.sessionProtocol === "DIRECT_STREAM";
  const activeSess = profile?.id ? findActiveSessionByProfileId(profile.id) : null;
  const isOnline = explicitOnline !== null
    ? Boolean(explicitOnline)
    : (Boolean(status?.online) || Boolean(activeSess));
  const probeRoute = String(status?.probeRoute || "").trim().toLowerCase();
  const tunnelRoute = status?.tunnelReady ? String(status?.tunnelRoute || "").trim().toLowerCase() : "";
  const liveRoute = String(activeSess?.activeRoute || "").trim().toLowerCase();
  if (isOnline && (probeRoute.startsWith("lan") || tunnelRoute.startsWith("lan") || liveRoute.startsWith("lan"))) {
    return "LAN";
  }
  if (isOnline && (probeRoute.startsWith("overlay") || tunnelRoute.startsWith("overlay") || liveRoute.startsWith("overlay"))) {
    return "vLAN";
  }
  switch (profile?.transportMode) {
    case "RELAY_ONLY":
      return "中继";
    case "DIRECT_TCP":
      return isStream ? "P2P" : "直连";
    default:
      return "P2P";
  }
}

function formatDeviceListSummary(profile, status, isOnline, isOffline) {
  const parts = [];
  if (isOnline && status?.latencyMs > 0) {
    parts.push(`${status.latencyMs}ms`);
  } else if (isOffline) {
    parts.push("离线");
  }
  parts.push(isProfileHeadless(profile, status) ? "无桌面" : protocolBadgeLabel(profile?.sessionProtocol));
  parts.push(resolveDeviceTransportLabel(profile, status, isOnline));
  return parts.join(" · ");
}

function formatRouteAddrForDisplay(raw) {
  const s = String(raw || "").trim();
  if (!s) return "";
  if (s.startsWith("[")) {
    const closeIdx = s.indexOf("]");
    if (closeIdx > 1) {
      return s.slice(1, closeIdx);
    }
  }
  const firstColon = s.indexOf(":");
  const lastColon = s.lastIndexOf(":");
  if (firstColon > 0 && firstColon === lastColon) {
    const portPart = s.slice(firstColon + 1);
    if (/^\d+$/.test(portPart)) {
      return s.slice(0, firstColon);
    }
  }
  return s;
}

function routeDisplaySortRank(kind) {
  const lower = String(kind || "").trim().toLowerCase();
  if (lower.startsWith("relay")) return 6;
  const isV6 = lower.endsWith("-v6") || lower.endsWith("v6");
  const isLan = lower.startsWith("lan-") || lower.startsWith("direct-");
  const isOverlay = lower.startsWith("overlay");
  if (!isV6 && isLan) return 0;
  if (!isV6 && isOverlay) return 1;
  if (!isV6) return 2;
  if (isLan) return 3;
  if (isOverlay) return 4;
  return 5;
}

function routeCandidateOutranksForDisplay(cand, best, activeRoute, activeAddr) {
  const isCur = (c) =>
    Boolean(activeRoute) &&
    c?.kind === activeRoute &&
    (!c?.addr || !activeAddr || c?.addr === activeAddr);
  const candCur = isCur(cand);
  const bestCur = isCur(best);
  if (candCur !== bestCur) return candCur;

  const candReach = Boolean(cand?.reachable);
  const bestReach = Boolean(best?.reachable);
  if (candReach !== bestReach) return candReach;

  if (candReach) {
    const candRtt = Number(cand?.rttMs || 0);
    const bestRtt = Number(best?.rttMs || 0);
    const candHasRtt = candRtt > 0;
    const bestHasRtt = bestRtt > 0;
    if (candHasRtt !== bestHasRtt) return candHasRtt;
    if (candHasRtt && candRtt !== bestRtt) return candRtt < bestRtt;
    const candLoss = Number(cand?.lossPct || 0);
    const bestLoss = Number(best?.lossPct || 0);
    if (candLoss !== bestLoss) return candLoss < bestLoss;
  }
  return false;
}

function sortRouteCandidatesForDisplay(cands, activeRoute = "", activeAddr = "") {
  const deduped = [];
  const indexByKey = new Map();
  for (const cand of cands || []) {
    const kindLower = String(cand?.kind || "").trim().toLowerCase();
    if (kindLower.startsWith("relay")) {
      deduped.push(cand);
      continue;
    }
    const nodeDisp = (
      (cand?.nodeName && String(cand.nodeName).trim()) ||
      formatRouteAddrForDisplay(cand?.addr)
    ).toLowerCase();
    if (!nodeDisp) {
      deduped.push(cand);
      continue;
    }
    const key = `${kindLower}|${nodeDisp}`;
    if (indexByKey.has(key)) {
      const idx = indexByKey.get(key);
      if (routeCandidateOutranksForDisplay(cand, deduped[idx], activeRoute, activeAddr)) {
        deduped[idx] = cand;
      }
      continue;
    }
    indexByKey.set(key, deduped.length);
    deduped.push(cand);
  }
  return deduped.sort(
    (a, b) => routeDisplaySortRank(a?.kind) - routeDisplaySortRank(b?.kind)
  );
}

let activeRemoteCardRenderer = null;

function renderActiveRemoteCard(sessionsOrSession) {
  if (!activeRemoteCardRenderer) {
    activeRemoteCardRenderer = LdqActiveRemoteCard.createActiveRemoteCardRenderer({
      expandedActiveRemoteIds,
      appApi,
      onSnapUpdated: (next) => {
        currentClientSnap = next;
        renderRemoteClientUI(next);
      },
      showToast,
      transportModeLabel,
      protocolBadgeLabel,
      formatBytesHuman,
      sortRouteCandidatesForDisplay,
      formatRouteAddrForDisplay,
      controlledStatusSvgIcon,
      onToggleDetails: () => {
        renderActiveRemoteCard(getActiveSessions());
      },
      isCollapsed: () => activeRemoteCollapsed,
      onApplyCollapse: applyActiveRemoteCollapseUI,
    });
  }
  activeRemoteCardRenderer.renderActiveRemoteCard(sessionsOrSession);
}

function getStandalonePortForwards(snap = currentClientSnap) {
  return Array.isArray(snap?.standalonePortForwards) ? snap.standalonePortForwards.filter((x) => x && x.profileId) : [];
}

function findStandalonePortForward(profileId, snap = currentClientSnap) {
  if (!profileId) return null;
  return getStandalonePortForwards(snap).find((x) => x.profileId === profileId) || null;
}

function renderActivePortForwardCard(list) {
  const card = document.getElementById("activePortForwardCard");
  const iconEl = document.getElementById("activePortForwardIcon");
  const listEl = document.getElementById("activePortForwardList");
  const countTag = document.getElementById("activePortForwardCountTag");
  const stopAllBtn = document.getElementById("stopAllPortForwardBtn");
  if (!card || !listEl) return;

  const items = Array.isArray(list) ? list.filter((x) => x && x.profileId) : [];
  if (items.length === 0) {
    card.classList.add("hidden");
    listEl.innerHTML = "";
    if (countTag) countTag.classList.add("hidden");
    if (stopAllBtn) stopAllBtn.classList.add("hidden");
    return;
  }

  card.classList.remove("hidden");
  if (iconEl) {
    iconEl.innerHTML = portForwardSvgIcon(15);
  }
  if (countTag) {
    countTag.textContent = `${items.length} 台`;
    countTag.classList.remove("hidden");
  }
  if (stopAllBtn) {
    stopAllBtn.classList.toggle("hidden", items.length === 0);
  }
  applyActivePortForwardCollapseUI();

  listEl.innerHTML = "";
  items.forEach((pf) => {
    const row = document.createElement("div");
    row.className = "active-pf-item";

    const meta = document.createElement("div");
    meta.className = "active-pf-meta";

    const topRow = document.createElement("div");
    topRow.className = "utility-title-row";
    const dot = document.createElement("span");
    dot.className = `dot ${pf.connected ? "dot-success" : (pf.connecting ? "dot-warn" : "dot-danger")}`;
    topRow.appendChild(dot);

    const nameSpan = document.createElement("span");
    nameSpan.className = "active-remote-session-name";
    nameSpan.textContent = pf.profileName || pf.profileId;
    topRow.appendChild(nameSpan);

    const statusTag = document.createElement("span");
    statusTag.className = `tag ${pf.connected ? "tag-info" : ""}`;
    if (pf.connecting) {
      statusTag.textContent = "连接中";
    } else if (pf.connected) {
      statusTag.textContent = pf.modeLabel || "已连接";
    } else {
      statusTag.textContent = "重连中";
    }
    topRow.appendChild(statusTag);

    const subRow = document.createElement("div");
    subRow.className = "switch-sub mono-small";
    const enabledCnt = (pf.portForwards || []).filter((r) => r.enabled).length;
    const activeCnt = (pf.portForwardStatuses || []).filter((s) => s.active).length;
    const totalCnt = (pf.portForwards || []).length;
    const firstRuleErr = (pf.portForwardStatuses || []).find((s) => s.enabled && s.error)?.error || "";
    const loopRuleErr = (pf.portForwardStatuses || []).find((s) => s.enabled && s.error && (String(s.error).includes("循环端口映射") || String(s.error).includes("循环回环")))?.error || "";
    if (loopRuleErr) {
      const announceKey = `${pf.profileId}|${loopRuleErr}`;
      if (!announcedPfLoopKeys.has(announceKey)) {
        announcedPfLoopKeys.add(announceKey);
        showToast(`${pf.profileName || "端口映射"}：${loopRuleErr}`, true);
      }
    } else {
      for (const key of Array.from(announcedPfLoopKeys)) {
        if (key.startsWith(`${pf.profileId}|`)) {
          announcedPfLoopKeys.delete(key);
        }
      }
    }
    const trafficTxt = `↑${formatBytesHuman(pf.bytesSent || 0)} ↓${formatBytesHuman(pf.bytesReceived || 0)}`;
    if (pf.error) {
      subRow.classList.add("is-error");
      subRow.textContent = `${pf.error} · 规则 ${activeCnt}/${enabledCnt}`;
    } else if (firstRuleErr) {
      subRow.classList.add("is-error");
      subRow.textContent = `${firstRuleErr} · 规则 ${activeCnt}/${enabledCnt}`;
    } else if (totalCnt === 0) {
      subRow.textContent = `暂无规则 · ${trafficTxt}`;
    } else {
      subRow.textContent = `运行 ${activeCnt}/${enabledCnt} 条规则 · ${trafficTxt}`;
    }

    meta.appendChild(topRow);
    meta.appendChild(subRow);

    const actions = document.createElement("div");
    actions.className = "btn-row";

    const manageBtn = document.createElement("button");
    manageBtn.type = "button";
    manageBtn.className = "btn btn-xs btn-outline";
    manageBtn.textContent = "管理";
    manageBtn.onclick = () => {
      const prof = findRemoteProfileById(pf.profileId);
      if (prof) openPortForwardModal(prof);
    };
    actions.appendChild(manageBtn);

    const stopBtn = document.createElement("button");
    stopBtn.type = "button";
    stopBtn.className = "btn btn-xs btn-danger-outline";
    stopBtn.textContent = "断开";
    stopBtn.onclick = async () => {
      stopBtn.disabled = true;
      try {
        const next = await appApi().StopStandalonePortForward(pf.profileId);
        currentClientSnap = next;
        renderRemoteClientUI(next);
        showToast(`已停止 ${pf.profileName || "设备"} 的独立端口映射`);
      } catch (err) {
        showToast(`停止失败：${err?.message || err}`, true);
      } finally {
        stopBtn.disabled = false;
      }
    };
    actions.appendChild(stopBtn);

    row.appendChild(meta);
    row.appendChild(actions);
    listEl.appendChild(row);
  });
}

const RESERVED_HOST_REVERSE_PORTS = new Map([
  [3389, "RDP 服务端口"],
  [34880, "LDQ 隧道服务端口"],
  [34881, "LDQ 局域网发现端口"],
  [34890, "LDQ 视频串流端口"],
]);

function normalizePortForwardRuleJS(rule) {
  const dir = String(rule?.direction || "").toLowerCase() === "reverse" ? "reverse" : "forward";
  return {
    id: String(rule?.id || "").trim() || `pf-${Date.now().toString(16)}-${Math.random().toString(16).slice(2, 8)}`,
    name: String(rule?.name || "").trim(),
    direction: dir,
    enabled: Boolean(rule?.enabled),
    localPort: Number(rule?.localPort) || 0,
    remotePort: Number(rule?.remotePort) || 0,
    remoteHost: String(rule?.remoteHost || "").trim().replace(/^\[|\]$/g, "") || "127.0.0.1",
    localHost: String(rule?.localHost || "").trim().replace(/^\[|\]$/g, "") || "127.0.0.1",
  };
}

function validatePortForwardRulesJS(rules) {
  const usedForwardLocal = new Set();
  const usedReverseRemote = new Set();
  for (const raw of rules || []) {
    const r = normalizePortForwardRuleJS(raw);
    if (!Number.isInteger(r.localPort) || r.localPort < 1 || r.localPort > 65535) {
      return `本机端口 ${r.localPort || ""} 无效（需在 1..65535 之间）`;
    }
    if (!Number.isInteger(r.remotePort) || r.remotePort < 1 || r.remotePort > 65535) {
      return `被控端端口 ${r.remotePort || ""} 无效（需在 1..65535 之间）`;
    }
    if (r.direction === "reverse") {
      if (RESERVED_HOST_REVERSE_PORTS.has(r.remotePort)) {
        return `被控端端口 ${r.remotePort} 为 ${RESERVED_HOST_REVERSE_PORTS.get(r.remotePort)}，不能用于反向监听映射`;
      }
      if (r.enabled) {
        if (usedReverseRemote.has(r.remotePort)) {
          return `启用中的反向映射被控端端口 ${r.remotePort} 不能重复`;
        }
        usedReverseRemote.add(r.remotePort);
      }
    } else if (r.enabled) {
      if (usedForwardLocal.has(r.localPort)) {
        return `启用中的正向映射本机端口 ${r.localPort} 不能重复`;
      }
      usedForwardLocal.add(r.localPort);
    }
  }
  return "";
}

function setPortForwardEditorDirection(dir) {
  pfEditorDirection = dir === "reverse" ? "reverse" : "forward";
  document.querySelectorAll("#pfEditorDirSeg .pf-seg-btn").forEach((btn) => {
    btn.classList.toggle("active", btn.dataset.dir === pfEditorDirection);
  });
  const hostLbl = document.getElementById("pfEdTargetHostLabel");
  const hint = document.getElementById("pfEdDirectionHint");
  if (hostLbl) {
    hostLbl.textContent = pfEditorDirection === "reverse" ? "本机目标地址" : "被控端目标地址";
  }
  if (hint) {
    hint.textContent = pfEditorDirection === "reverse"
      ? "反向：在被控端监听 127.0.0.1:被控端端口，经加密隧道转发到控制端 目标地址:控制端端口。"
      : "正向：在本机监听 127.0.0.1:控制端端口，经加密隧道转发到被控端 目标地址:被控端端口。";
  }
}

function openPortForwardRuleEditor(rule = null) {
  const card = document.getElementById("pfRuleEditorCard");
  const titleEl = document.getElementById("pfEditorTitle");
  const errBanner = document.getElementById("pfEdValidationBanner");
  if (!card) return;
  pfEditingNewRule = !rule;
  pfEditingRuleId = rule ? rule.id : "";
  if (titleEl) titleEl.textContent = rule ? "编辑 TCP 端口映射" : "新增 TCP 端口映射";
  setPortForwardEditorDirection(rule?.direction || "forward");
  document.getElementById("pfEdName").value = rule?.name || "";
  document.getElementById("pfEdLocalPort").value = rule?.localPort > 0 ? String(rule.localPort) : "";
  document.getElementById("pfEdRemotePort").value = rule?.remotePort > 0 ? String(rule.remotePort) : "";
  document.getElementById("pfEdTargetHost").value = rule
    ? (rule.direction === "reverse" ? (rule.localHost || "127.0.0.1") : (rule.remoteHost || "127.0.0.1"))
    : "127.0.0.1";
  if (errBanner) {
    errBanner.textContent = "";
    errBanner.classList.add("hidden");
  }
  card.classList.remove("hidden");
}

function closePortForwardRuleEditor() {
  pfEditingNewRule = false;
  pfEditingRuleId = "";
  document.getElementById("pfRuleEditorCard")?.classList.add("hidden");
  const errBanner = document.getElementById("pfEdValidationBanner");
  if (errBanner) {
    errBanner.textContent = "";
    errBanner.classList.add("hidden");
  }
}

function openPortForwardModal(profile) {
  if (!profile?.id) return;
  pfModalProfileId = profile.id;
  closePortForwardRuleEditor();
  renderPortForwardModal(false);
  document.getElementById("portForwardModal")?.classList.remove("hidden");
}

function closePortForwardModal() {
  pfModalProfileId = "";
  closePortForwardRuleEditor();
  document.getElementById("portForwardModal")?.classList.add("hidden");
}

function renderPortForwardModal(preserveEditor = false) {
  const modal = document.getElementById("portForwardModal");
  const p = findRemoteProfileById(pfModalProfileId);
  if (!modal || !p) {
    if (pfModalProfileId) closePortForwardModal();
    return;
  }

  const pfEntry = findStandalonePortForward(p.id);
  const rcSess = findActiveSessionByProfileId(p.id);
  const st = currentClientSnap?.hostStatuses?.[p.id] || null;
  const controlDenied = isProfileControlDenied(p, st, Boolean(rcSess));
  const idleAccessDenied = isProfileIdleAccessDenied(p, st, false);
  const isDirectTcp = p.transportMode === "DIRECT_TCP";

  const titleEl = document.getElementById("pfModalTitle");
  const subEl = document.getElementById("pfModalSubtitle");
  if (titleEl) titleEl.textContent = `TCP 端口映射 · ${p.name || p.tunnelRoom || "远端主机"}`;
  if (subEl) {
    if (pfEntry?.connected) {
      subEl.textContent = `已建立端口映射隧道 (${pfEntry.modeLabel || "隧道"})`;
    } else if (pfEntry?.connecting) {
      subEl.textContent = "正在建立端口映射隧道...";
    } else if (rcSess?.active) {
      subEl.textContent = "当前在远控会话内运行；开启下方独立开关后，断开远控仍将保持映射";
    } else {
      subEl.textContent = "不依赖远控状态，断开远控后仍可独立运行";
    }
  }

  const sw = document.getElementById("pfStandaloneToggle");
  const swSub = document.getElementById("pfStandaloneSwitchDesc");
  if (sw) {
    sw.checked = Boolean(pfEntry);
    sw.disabled = pfStandalonePending || pfSavingRules || isDirectTcp || ((controlDenied || idleAccessDenied) && !pfEntry);
  }
  if (swSub) {
    if (isDirectTcp) {
      swSub.textContent = "IP 直连模式未使用加密隧道，无法开启独立端口映射";
    } else if (controlDenied && !pfEntry) {
      swSub.textContent = "对方未允许你控制此设备，无法建立端口映射隧道";
    } else if (idleAccessDenied && !pfEntry) {
      swSub.textContent = "对方未开启“允许未远控本机时查看文件或转发端口”，无法开启独立端口映射";
    } else if (pfEntry) {
      swSub.textContent = "已开启：端口映射正在独立通道运行，多设备可同时开启，远控断开也不会中断";
    } else {
      swSub.textContent = "开启后无需连接远控桌面即可运行端口转发，断开远控时也不会中断";
    }
  }

  const statusBanner = document.getElementById("pfStatusBanner");
  if (statusBanner) {
    if (pfStandalonePending) {
      statusBanner.textContent = "正在同步独立端口映射连接状态...";
      statusBanner.className = "inline-banner";
    } else if (pfEntry?.error) {
      statusBanner.textContent = pfEntry.error;
      statusBanner.className = "inline-banner error";
    } else if (pfEntry?.connecting) {
      statusBanner.textContent = "正在连接独立端口映射隧道...";
      statusBanner.className = "inline-banner warn";
    } else {
      statusBanner.textContent = "";
      statusBanner.className = "inline-banner hidden";
    }
  }

  document.getElementById("pfDirectTcpBanner")?.classList.toggle("hidden", !isDirectTcp);
  const revUnsupported = Boolean(pfEntry?.reverseForwardUnsupported || rcSess?.reverseForwardUnsupported);
  document.getElementById("pfReverseUnsupportedBanner")?.classList.toggle("hidden", isDirectTcp || !revUnsupported);

  const addBtn = document.getElementById("pfAddRuleBtn");
  if (addBtn) addBtn.disabled = isDirectTcp || pfSavingRules;
  if (!preserveEditor) {
    closePortForwardRuleEditor();
  }

  const rules = Array.isArray(p.portForwards) ? p.portForwards : [];
  const statuses = pfEntry?.portForwardStatuses || rcSess?.portForwardStatuses || [];
  const statusById = new Map(statuses.map((s) => [s.ruleId, s]));
  const hasLiveRunner = Boolean(pfEntry || (rcSess?.active && !isDirectTcp));

  const listEl = document.getElementById("pfRuleList");
  if (!listEl) return;
  listEl.innerHTML = "";
  if (isDirectTcp) {
    return;
  }
  if (rules.length === 0) {
    const empty = document.createElement("div");
    empty.className = "switch-sub";
    empty.textContent = "暂无映射规则，点击右上角「+ 新增规则」添加正向或反向端口映射。";
    listEl.appendChild(empty);
    return;
  }

  rules.forEach((rule, idx) => {
    const isRev = rule.direction === "reverse";
    const card = document.createElement("div");
    card.className = "pf-rule-card";

    const switchLabel = document.createElement("label");
    switchLabel.className = "switch-row";
    switchLabel.style.padding = "0";
    switchLabel.style.border = "none";
    switchLabel.style.background = "transparent";

    const txtCol = document.createElement("div");
    const rTitle = document.createElement("div");
    rTitle.className = "switch-title";
    rTitle.textContent = `[${isRev ? "反向" : "正向"}] ${rule.name || `规则 ${idx + 1}`}`;
    const rSub = document.createElement("div");
    rSub.className = "switch-sub mono-small";
    rSub.textContent = isRev
      ? `被控端 127.0.0.1:${rule.remotePort} → 控制端 ${rule.localHost || "127.0.0.1"}:${rule.localPort}`
      : `控制端 127.0.0.1:${rule.localPort} → 被控端 ${rule.remoteHost || "127.0.0.1"}:${rule.remotePort}`;
    txtCol.appendChild(rTitle);
    txtCol.appendChild(rSub);

    const chk = document.createElement("input");
    chk.type = "checkbox";
    chk.checked = Boolean(rule.enabled);
    chk.disabled = pfSavingRules;
    chk.onchange = async () => {
      const nextRules = rules.map((r) => (r.id === rule.id ? { ...r, enabled: chk.checked } : r));
      await savePortForwardRulesFromModal(nextRules);
    };
    const pill = document.createElement("span");
    pill.className = "slider-pill";
    switchLabel.appendChild(txtCol);
    switchLabel.appendChild(chk);
    switchLabel.appendChild(pill);

    const foot = document.createElement("div");
    foot.className = "pf-rule-foot";

    const stEl = document.createElement("div");
    const ruleSt = statusById.get(rule.id);
    if (!rule.enabled) {
      stEl.className = "pf-rule-status";
      stEl.textContent = "已停用";
    } else if (!hasLiveRunner) {
      stEl.className = "pf-rule-status";
      stEl.textContent = "未运行（请开启上方独立开关或进入远控）";
    } else if (ruleSt?.error) {
      stEl.className = "pf-rule-status is-error";
      stEl.textContent = ruleSt.error;
    } else if (ruleSt?.active) {
      stEl.className = "pf-rule-status is-active";
      stEl.textContent = `运行中 · ${ruleSt.activeConns || 0} 连接 · ↑${formatBytesHuman(ruleSt.bytesTx || 0)} ↓${formatBytesHuman(ruleSt.bytesRx || 0)}`;
    } else {
      stEl.className = "pf-rule-status is-pending";
      stEl.textContent = "正在同步映射...";
    }

    const btnRow = document.createElement("div");
    btnRow.className = "btn-row";
    const editBtn = document.createElement("button");
    editBtn.type = "button";
    editBtn.className = "btn btn-xs btn-outline";
    editBtn.textContent = "编辑";
    editBtn.disabled = pfSavingRules;
    editBtn.onclick = () => openPortForwardRuleEditor(rule);

    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn btn-xs btn-danger-outline";
    delBtn.textContent = "删除";
    delBtn.disabled = pfSavingRules;
    delBtn.onclick = async () => {
      const nextRules = rules.filter((r) => r.id !== rule.id);
      await savePortForwardRulesFromModal(nextRules);
    };
    btnRow.appendChild(editBtn);
    btnRow.appendChild(delBtn);

    foot.appendChild(stEl);
    foot.appendChild(btnRow);

    card.appendChild(switchLabel);
    card.appendChild(foot);
    listEl.appendChild(card);
  });
}

async function savePortForwardRulesFromModal(nextRules) {
  if (!pfModalProfileId || pfSavingRules) return false;
  const normalized = (nextRules || []).map(normalizePortForwardRuleJS);
  const valErr = validatePortForwardRulesJS(normalized);
  if (valErr) {
    showToast(valErr, true);
    renderPortForwardModal(true);
    return false;
  }
  pfSavingRules = true;
  renderPortForwardModal(true);
  try {
    const next = await appApi().SaveProfilePortForwards(pfModalProfileId, normalized);
    currentClientSnap = next;
    renderRemoteClientUI(next);
    return true;
  } catch (err) {
    showToast(`保存端口映射失败：${err?.message || err}`, true);
    return false;
  } finally {
    pfSavingRules = false;
    if (pfModalProfileId) renderPortForwardModal(true);
  }
}

function getLocalOSClient() {
  return normalizeHostOSClient(currentClientSnap?.localOs || currentSnapshot?.hostOs) || (/mac/i.test(navigator.platform || navigator.userAgent || "") ? "darwin" : (/linux/i.test(navigator.platform || navigator.userAgent || "") ? "linux" : "windows"));
}

function getStandaloneMounts(snap = currentClientSnap) {
  return Array.isArray(snap?.standaloneMounts) ? snap.standaloneMounts.filter((x) => x && x.id) : [];
}

function findStandaloneMountsByProfile(profileId, snap = currentClientSnap) {
  if (!profileId) return [];
  return getStandaloneMounts(snap).filter((x) => x.peerId === profileId);
}

function formatMountRuleFromStatus(m) {
  return {
    id: String(m?.id || ""),
    name: String(m?.name || ""),
    remotePath: String(m?.remotePath || ""),
    mountPoint: m?.autoMountPoint ? "" : String(m?.mountPoint || ""),
    readOnly: Boolean(m?.readOnly),
    allowOther: Boolean(m?.allowOther),
    autoStart: Boolean(m?.autoStart),
    enabled: Boolean(m?.enabled),
  };
}

function formatMountRemoteDisplay(m, profile) {
  const rp = String(m?.remotePath || "").trim();
  if (rp) return rp;
  const ros = normalizeHostOSClient(m?.remoteOs || profile?.hostOs);
  if (ros === "windows") return "全部磁盘";
  if (ros === "android") return "内部存储";
  return "/";
}

function openDiskMountRuleEditor(rule = null) {
  const card = document.getElementById("dmRuleEditorCard");
  const titleEl = document.getElementById("dmEditorTitle");
  const errBanner = document.getElementById("dmEdValidationBanner");
  if (!card) return;
  const localOs = getLocalOSClient();
  dmEditingNewRule = !rule;
  dmEditingRuleId = rule ? rule.id : "";
  if (titleEl) titleEl.textContent = rule ? "编辑磁盘挂载" : "新增磁盘挂载";
  const mpLabel = document.getElementById("dmEdMountPointLabel");
  const mpInput = document.getElementById("dmEdMountPoint");
  if (localOs === "windows") {
    if (mpLabel) mpLabel.textContent = "本地盘符（可选）";
    if (mpInput) mpInput.placeholder = "留空自动选择，如 Z:";
  } else {
    if (mpLabel) mpLabel.textContent = "本地挂载目录（可选）";
    if (mpInput) mpInput.placeholder = "留空默认 ~/ldq-mounts/<设备>";
  }
  document.getElementById("dmEdAllowOtherRow")?.classList.toggle("hidden", localOs !== "linux");
  document.getElementById("dmEdName").value = rule?.name || "";
  document.getElementById("dmEdMountPoint").value = rule?.mountPoint || "";
  document.getElementById("dmEdRemotePath").value = rule?.remotePath || "";
  document.getElementById("dmEdReadOnly").checked = Boolean(rule?.readOnly);
  document.getElementById("dmEdAllowOther").checked = Boolean(rule?.allowOther);
  document.getElementById("dmEdAutoStart").checked = Boolean(rule?.autoStart);
  if (errBanner) {
    errBanner.textContent = "";
    errBanner.classList.add("hidden");
  }
  card.classList.remove("hidden");
}

function closeDiskMountRuleEditor() {
  dmEditingNewRule = false;
  dmEditingRuleId = "";
  document.getElementById("dmRuleEditorCard")?.classList.add("hidden");
  const errBanner = document.getElementById("dmEdValidationBanner");
  if (errBanner) {
    errBanner.textContent = "";
    errBanner.classList.add("hidden");
  }
}

function renderWinFspBanner() {
  const banner = document.getElementById("dmWinFspBanner");
  const textEl = document.getElementById("dmWinFspText");
  const recheckBtn = document.getElementById("dmWinFspRecheckBtn");
  const guideBtn = document.getElementById("dmWinFspGuideBtn");
  if (!banner || !textEl) return;

  if (getLocalOSClient() !== "windows") {
    banner.className = "inline-banner dm-winfsp-bar hidden";
    return;
  }

  if (winFspChecking && !cachedWinFspStatus) {
    banner.className = "inline-banner dm-winfsp-bar";
    textEl.textContent = "正在检测 WinFsp 安装状态...";
    if (recheckBtn) recheckBtn.classList.add("hidden");
    if (guideBtn) guideBtn.classList.add("hidden");
    return;
  }

  if (cachedWinFspStatus?.installed) {
    const ver = cachedWinFspStatus.version ? ` (${cachedWinFspStatus.version})` : "";
    banner.className = "inline-banner success dm-winfsp-bar";
    textEl.textContent = `WinFsp 已安装${ver} · 优先使用 WinFsp 原生挂载`;
    if (recheckBtn) {
      recheckBtn.disabled = winFspChecking;
      recheckBtn.classList.remove("hidden");
    }
    if (guideBtn) guideBtn.classList.add("hidden");
    return;
  }

  banner.className = "inline-banner warn dm-winfsp-bar";
  textEl.textContent = "WinFsp 未安装，降级为 WebDAV 挂载方式";
  if (recheckBtn) {
    recheckBtn.disabled = winFspChecking;
    recheckBtn.classList.add("hidden");
  }
  if (guideBtn) {
    guideBtn.disabled = winFspChecking;
    guideBtn.classList.remove("hidden");
  }
}

async function refreshWinFspStatus(showResultToast = false) {
  if (getLocalOSClient() !== "windows") return;
  if (winFspChecking) return;
  winFspChecking = true;
  renderWinFspBanner();
  try {
    if (typeof appApi()?.GetWinFspStatus === "function") {
      cachedWinFspStatus = await appApi().GetWinFspStatus();
    } else {
      cachedWinFspStatus = { supported: true, installed: false };
    }
    if (showResultToast) {
      if (cachedWinFspStatus?.installed) {
        const ver = cachedWinFspStatus.version ? ` (${cachedWinFspStatus.version})` : "";
        showToast(`已检测到 WinFsp${ver}`);
        closeWinFspGuideModal();
      } else {
        showToast("仍未检测到 WinFsp，请完成安装后重试", true);
      }
    }
  } catch (err) {
    if (showResultToast) {
      showToast(`检测 WinFsp 失败：${err?.message || err}`, true);
    }
  } finally {
    winFspChecking = false;
    renderWinFspBanner();
  }
}

function openWinFspGuideModal() {
  document.getElementById("winfspGuideModal")?.classList.remove("hidden");
}

function closeWinFspGuideModal() {
  document.getElementById("winfspGuideModal")?.classList.add("hidden");
}

function openDiskMountModal(profile) {
  if (!profile?.id) return;
  dmModalProfileId = profile.id;
  closeDiskMountRuleEditor();
  renderDiskMountModal(false);
  document.getElementById("diskMountModal")?.classList.remove("hidden");
  if (getLocalOSClient() === "windows") {
    void refreshWinFspStatus(false);
  }
}

function closeDiskMountModal() {
  dmModalProfileId = "";
  closeDiskMountRuleEditor();
  document.getElementById("diskMountModal")?.classList.add("hidden");
}

function renderDiskMountModal(preserveEditor = false) {
  const modal = document.getElementById("diskMountModal");
  const p = findRemoteProfileById(dmModalProfileId);
  if (!modal || !p) {
    if (dmModalProfileId) closeDiskMountModal();
    return;
  }

  const localOs = getLocalOSClient();
  const entries = findStandaloneMountsByProfile(p.id);
  const mountedEntries = entries.filter((m) => m.mounted);
  const connectingEntries = entries.filter((m) => !m.mounted && m.connecting);
  const errEntry = entries.find((m) => m.error);
  const anyActive = mountedEntries.length > 0 || connectingEntries.length > 0;
  const rcSess = findActiveSessionByProfileId(p.id);
  const st = currentClientSnap?.hostStatuses?.[p.id] || null;
  const controlDenied = isProfileControlDenied(p, st, Boolean(rcSess));
  const idleAccessDenied = isProfileIdleAccessDenied(p, st, false);
  const isDirectTcp = p.transportMode === "DIRECT_TCP";

  const titleEl = document.getElementById("dmModalTitle");
  const subEl = document.getElementById("dmModalSubtitle");
  if (titleEl) titleEl.textContent = `磁盘挂载 · ${p.name || p.tunnelRoom || "远端主机"}`;
  if (subEl) {
    if (mountedEntries.length > 0) {
      const mps = mountedEntries.map((m) => m.mountPoint || (localOs === "windows" ? "自动盘符" : "默认目录")).join("、");
      const rawBackend = String(mountedEntries[0].backend || "").toLowerCase();
      const backendLabel =
        rawBackend === "winfsp" ? "WinFsp" :
        rawBackend === "webdav" ? "WebDAV" :
        rawBackend === "nfsv3" ? "NFSv3" :
        rawBackend === "fuse" ? "FUSE" : "";
      const metaParts = [backendLabel, mountedEntries[0].modeLabel || ""].filter(Boolean).join(" · ");
      subEl.textContent = `已挂载 ${mps}${metaParts ? ` (${metaParts})` : ""}`;
    } else if (connectingEntries.length > 0) {
      subEl.textContent = "正在连接并挂载远端文件系统...";
    } else {
      subEl.textContent = "不依赖远控状态，与 ldq mount CLI 实时同步";
    }
  }

  const backendHint = document.getElementById("dmBackendHint");
  if (backendHint) {
    if (localOs === "windows") {
      backendHint.textContent = cachedWinFspStatus?.installed
        ? "WinFsp 原生挂载 · 与 ldq mount 实时同步"
        : "零驱动本地回环 WebDAV · 与 ldq mount 实时同步";
    } else if (localOs === "darwin") {
      backendHint.textContent = "零驱动本地回环 NFSv3 · 与 ldq mount 实时同步";
    } else {
      backendHint.textContent = "纯 Go FUSE 挂载 · 与 ldq mount 实时同步";
    }
  }

  const sw = document.getElementById("dmMasterToggle");
  const swSub = document.getElementById("dmSwitchDesc");
  if (sw) {
    sw.checked = anyActive;
    sw.disabled = dmTogglePending || dmSavingRules || isDirectTcp || ((controlDenied || idleAccessDenied) && !anyActive);
  }
  if (swSub) {
    if (isDirectTcp) {
      swSub.textContent = "IP 直连模式未使用加密隧道，无法开启远程磁盘挂载";
    } else if (controlDenied && !anyActive) {
      swSub.textContent = "对方未允许你控制此设备，无法挂载远端磁盘";
    } else if (idleAccessDenied && !anyActive) {
      swSub.textContent = "对方未开启“允许未远控本机时查看文件或转发端口”，无法挂载远端磁盘";
    } else if (anyActive) {
      swSub.textContent = "已开启：远端磁盘正在后台挂载，断开远控也不会中断；关闭将卸载全部";
    } else if (entries.length === 0) {
      swSub.textContent = "开启后将自动创建默认整盘挂载配置并立即挂载";
    } else {
      swSub.textContent = "开启后挂载已启用的配置，与 ldq mount 命令实时同步";
    }
  }

  const statusBanner = document.getElementById("dmStatusBanner");
  if (statusBanner) {
    if (dmTogglePending) {
      statusBanner.textContent = "正在执行挂载/卸载操作...";
      statusBanner.className = "inline-banner";
    } else if (errEntry?.error) {
      statusBanner.textContent = errEntry.error;
      statusBanner.className = "inline-banner error";
    } else if (connectingEntries.length > 0 && mountedEntries.length === 0) {
      statusBanner.textContent = "正在建立安全隧道并挂载远端文件系统...";
      statusBanner.className = "inline-banner warn";
    } else {
      statusBanner.textContent = "";
      statusBanner.className = "inline-banner hidden";
    }
  }

  document.getElementById("dmDirectTcpBanner")?.classList.toggle("hidden", !isDirectTcp);
  renderWinFspBanner();
  const addBtn = document.getElementById("dmAddRuleBtn");
  if (addBtn) addBtn.disabled = isDirectTcp || dmSavingRules || dmTogglePending;
  if (!preserveEditor) {
    closeDiskMountRuleEditor();
  }

  const listEl = document.getElementById("dmRuleList");
  if (!listEl) return;
  listEl.innerHTML = "";
  if (isDirectTcp) return;
  if (entries.length === 0) {
    const empty = document.createElement("div");
    empty.className = "switch-sub";
    empty.textContent = "暂无挂载配置，可直接打开上方开关一键挂载整台设备，或点击「+ 新增挂载」自定义盘符、目录和选项。";
    listEl.appendChild(empty);
    return;
  }

  entries.forEach((m, idx) => {
    const card = document.createElement("div");
    card.className = "pf-rule-card";

    const switchLabel = document.createElement("label");
    switchLabel.className = "switch-row";
    switchLabel.style.padding = "0";
    switchLabel.style.border = "none";
    switchLabel.style.background = "transparent";

    const txtCol = document.createElement("div");
    const tags = [m.readOnly ? "只读" : "读写"];
    if (m.autoStart && m.enabled) tags.push("自启");
    const rTitle = document.createElement("div");
    rTitle.className = "switch-title";
    rTitle.textContent = `${m.name || `挂载 ${idx + 1}`} · ${tags.join(" · ")}`;
    const rSub = document.createElement("div");
    rSub.className = "switch-sub mono-small";
    const mpDisplay = m.mountPoint || (localOs === "windows" ? "自动盘符" : "默认目录");
    rSub.textContent = `${formatMountRemoteDisplay(m, p)}  →  ${mpDisplay}`;
    txtCol.appendChild(rTitle);
    txtCol.appendChild(rSub);

    const chk = document.createElement("input");
    chk.type = "checkbox";
    chk.checked = Boolean(m.mounted || m.connecting);
    chk.disabled = dmTogglePending || dmSavingRules || ((controlDenied || idleAccessDenied) && !chk.checked);
    chk.onchange = async () => {
      if (!dmModalProfileId || dmTogglePending) return;
      const enable = chk.checked;
      dmTogglePending = true;
      renderDiskMountModal(true);
      try {
        const next = enable
          ? await appApi().StartDesktopMountRule(dmModalProfileId, m.id)
          : await appApi().StopDesktopMountRule(dmModalProfileId, m.id);
        currentClientSnap = next;
        renderRemoteClientUI(next);
        showToast(enable ? "已挂载远端磁盘" : "已卸载远端磁盘");
      } catch (err) {
        if (!isAuthCanceledError(err)) {
          showToast(`${enable ? "挂载" : "卸载"}失败：${err?.message || err}`, true);
        }
      } finally {
        dmTogglePending = false;
        if (dmModalProfileId) renderDiskMountModal(true);
      }
    };
    const pill = document.createElement("span");
    pill.className = "slider-pill";
    switchLabel.appendChild(txtCol);
    switchLabel.appendChild(chk);
    switchLabel.appendChild(pill);

    const foot = document.createElement("div");
    foot.className = "pf-rule-foot";

    const stEl = document.createElement("div");
    if (m.mounted && m.connected) {
      stEl.className = "pf-rule-status is-active";
      const rttTxt = m.rttMs > 0 ? ` ${Math.round(m.rttMs)}ms` : "";
      const routeTxt = m.modeLabel ? ` · ${m.modeLabel}${rttTxt}` : "";
      stEl.textContent = `已挂载${routeTxt}`;
    } else if (m.mounted && !m.connected) {
      stEl.className = "pf-rule-status is-pending";
      stEl.textContent = "隧道重连中（挂载保留）";
    } else if (m.connecting) {
      stEl.className = "pf-rule-status is-pending";
      stEl.textContent = "正在连接并挂载...";
    } else if (m.error) {
      stEl.className = "pf-rule-status is-error";
      stEl.textContent = m.error;
    } else {
      stEl.className = "pf-rule-status";
      stEl.textContent = m.enabled ? "未挂载" : "已停用";
    }

    const btnRow = document.createElement("div");
    btnRow.className = "btn-row";
    const editBtn = document.createElement("button");
    editBtn.type = "button";
    editBtn.className = "btn btn-xs btn-outline";
    editBtn.textContent = "编辑";
    editBtn.disabled = dmSavingRules || dmTogglePending;
    editBtn.onclick = () => openDiskMountRuleEditor(formatMountRuleFromStatus(m));

    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn btn-xs btn-danger-outline";
    delBtn.textContent = "删除";
    delBtn.disabled = dmSavingRules || dmTogglePending;
    delBtn.onclick = async () => {
      const nextRules = entries.filter((x) => x.id !== m.id).map(formatMountRuleFromStatus);
      await saveMountRulesFromModal(nextRules);
    };
    btnRow.appendChild(editBtn);
    btnRow.appendChild(delBtn);

    foot.appendChild(stEl);
    foot.appendChild(btnRow);

    card.appendChild(switchLabel);
    card.appendChild(foot);
    listEl.appendChild(card);
  });
}

async function saveMountRulesFromModal(nextRules) {
  if (!dmModalProfileId || dmSavingRules) return false;
  dmSavingRules = true;
  renderDiskMountModal(true);
  try {
    const next = await appApi().SaveProfileMountRules(dmModalProfileId, nextRules);
    currentClientSnap = next;
    renderRemoteClientUI(next);
    return true;
  } catch (err) {
    showToast(`保存磁盘挂载配置失败：${err?.message || err}`, true);
    return false;
  } finally {
    dmSavingRules = false;
    if (dmModalProfileId) renderDiskMountModal(true);
  }
}

function normalizeHostOSClient(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (s === "darwin" || s === "mac" || s === "macos" || s === "osx") return "darwin";
  if (s === "android") return "android";
  if (s === "windows" || s === "win" || s === "win32") return "windows";
  if (s === "linux") return "linux";
  return "";
}

function resolveProfileHostOS(profile, liveStatus) {
  return normalizeHostOSClient(liveStatus?.hostOs || profile?.hostOs || "");
}

function hostOsBadgeClassSuffix(hostOs) {
  const norm = normalizeHostOSClient(hostOs);
  if (norm === "darwin") return " is-mac";
  if (norm === "android") return " is-android";
  if (norm === "linux") return " is-linux";
  return "";
}

function hostOsDisplayName(hostOs) {
  const norm = normalizeHostOSClient(hostOs);
  if (norm === "darwin") return "Mac 主机";
  if (norm === "linux") return "Linux 主机";
  if (norm === "android") return "Android 设备";
  return "Windows 主机";
}

function linuxOsSvgIcon(size = 11) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 1024 1024" aria-hidden="true">${LINUX_TUX_SVG_PATHS}</svg>`;
}

function windowsOsSvgIcon() {
  return `<svg width="10" height="10" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M1 2.5L7.4 1.6V7.5H1V2.5ZM8.5 1.45L15 0.5V7.5H8.5V1.45ZM1 8.5H7.4V14.4L1 13.5V8.5ZM8.5 8.5H15V15.5L8.5 14.55V8.5Z"/></svg>`;
}

function macosOsSvgIcon(size = 11) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 1024 1024" fill="currentColor" aria-hidden="true"><path d="M844.710861 895.760011c-42.655239 63.982858-89.576001 123.700192-157.824383 127.965716s-89.576001-42.655239-166.35543-42.655239-102.372573 38.389715-166.355431 42.655239c-68.248382 4.265524-119.434668-68.248382-162.089907-127.965716-85.310477-127.965716-153.558859-362.569528-63.982858-516.128387 42.655239-76.77943 123.700192-123.700192 209.01067-127.965716 63.982858 0 127.965716 42.655239 166.35543 42.655238s115.169144-55.45181 196.214098-46.920762c72.513906 4.265524 145.027811 38.389715 187.68305 102.372573-68.248382 42.655239-110.90362 115.169144-110.903621 196.214097 0 89.576001 55.45181 170.620954 136.496764 204.745146-12.796572 51.186286-38.389715 102.372573-68.248382 145.027811M554.655239 76.77943c38.389715-42.655239 93.841525-72.513906 149.293335-76.77943 4.265524 59.717334-12.796572 119.434668-51.186287 162.089907-34.124191 46.920762-93.841525 72.513906-149.293335 72.513905-8.531048-55.45181 12.796572-115.169144 51.186287-157.824382z"/></svg>`;
}

function hostOsSvgIcon(hostOs, size = 11) {
  const norm = normalizeHostOSClient(hostOs);
  if (norm === "darwin") return macosOsSvgIcon(size);
  if (norm === "linux") return linuxOsSvgIcon(size);
  if (norm === "android") return androidOsSvgIcon(size);
  return windowsOsSvgIcon();
}

function androidOsSvgIcon(size = 14) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 1024 1024" fill="currentColor" aria-hidden="true"><path d="M808.398269 218.955161c20.458525 11.691232 27.566623 37.753501 15.876521 58.213157l-65.330296 114.329713c119.461015 74.88989 203.198446 202.202702 217.966199 350.95283 2.492185 25.107214-17.227161 46.882472-42.457572 46.882472H85.333333c-25.230411 0-44.949757-21.775258-42.457571-46.882472 14.120124-142.220715 91.287453-264.84528 202.445704-340.790817l-71.137484-124.491726c-11.691232-20.459656-4.583135-46.521925 15.876521-58.213157 20.459656-11.691232 46.523055-4.583135 58.214287 15.876521l71.589581 125.281766c58.218808-25.812486 122.559011-40.113448 190.028856-40.113448 60.891832 0 119.233837 11.648283 172.825431 32.893457l67.465324-118.061775c11.691232-20.459656 37.754631-27.567753 58.214287-15.876521zM317.895488 554.666667c-23.563302 0-42.666667 19.102234-42.666667 42.666666s19.103364 42.666667 42.666667 42.666667c23.565563 0 42.666667-19.102234 42.666667-42.666667s-19.101104-42.666667-42.666667-42.666666z m384 0c-23.563302 0-42.666667 19.102234-42.666667 42.666666s19.103364 42.666667 42.666667 42.666667c23.565563 0 42.666667-19.102234 42.666667-42.666667s-19.101104-42.666667-42.666667-42.666666z"/></svg>`;
}

function controlledSvgIcon(size = 12) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M 7 13 H 17 A 2.4 2.4 0 0 1 19.4 15.4 V 18 A 2.4 2.4 0 0 1 17 20.4 H 7 A 2.4 2.4 0 0 1 4.6 18 V 15.4 A 2.4 2.4 0 0 1 7 13 Z"/><path d="M 8.7 8.7 A 4.6 4.6 0 0 1 15.3 8.7"/><path d="M 5.9 5.9 A 8.6 8.6 0 0 1 18.1 5.9"/><path d="M 7.4 16.7 A 1.1 1.1 0 1 0 9.5 16.7 A 1.1 1.1 0 1 0 7.4 16.7 Z" fill="currentColor" stroke="none"/></svg>`;
}

function portForwardSvgIcon(size = 13) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M 14.8 3.8 H 19.6 A 1.2 1.2 0 0 1 20.8 5 V 8.4 A 1.2 1.2 0 0 1 19.6 9.6 H 14.8 A 1.2 1.2 0 0 1 13.6 8.4 V 5 A 1.2 1.2 0 0 1 14.8 3.8 Z"/><path d="M 15.8 3.8 V 2.8 H 18.6 V 3.8"/><path d="M 4.4 14.4 H 9.2 A 1.2 1.2 0 0 1 10.4 15.6 V 19 A 1.2 1.2 0 0 1 9.2 20.2 H 4.4 A 1.2 1.2 0 0 1 3.2 19 V 15.6 A 1.2 1.2 0 0 1 4.4 14.4 Z"/><path d="M 5.4 14.4 V 13.4 H 8.2 V 14.4"/><path d="M 10.4 4.8 C 6.8 5 4.6 7 4.6 10"/><path d="M 3 8.2 L 4.6 10.2 L 6.2 8.2"/><path d="M 13.6 19.2 C 17.2 19 19.4 17 19.4 14"/><path d="M 17.8 15.8 L 19.4 13.8 L 21 15.8"/></svg>`;
}

function diskMountSvgIcon(size = 13) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M 3.0 9.6 L 5.3 4.0 Q 5.9 2.6 7.5 2.6 H 16.5 Q 18.1 2.6 18.7 4.0 L 21.0 9.6"/><path d="M 3.0 9.6 H 21.0 V 12.8 Q 21.0 14.5 19.3 14.5 H 4.7 Q 3.0 14.5 3.0 12.8 Z"/><path d="M 6.4 12.0 H 9.8"/><circle cx="15.0" cy="12.0" r="0.85" fill="currentColor" stroke="none"/><circle cx="17.8" cy="12.0" r="0.85" fill="currentColor" stroke="none"/><path d="M 12.0 14.5 V 18.0"/><rect x="10.0" y="18.0" width="4.0" height="3.2" rx="0.8"/><path d="M 3.0 19.6 H 10.0"/><path d="M 14.0 19.6 H 21.0"/></svg>`;
}

function renderActiveDiskMountCard(list) {
  const card = document.getElementById("activeDiskMountCard");
  const iconEl = document.getElementById("activeDiskMountIcon");
  const listEl = document.getElementById("activeDiskMountList");
  const countTag = document.getElementById("activeDiskMountCountTag");
  const stopAllBtn = document.getElementById("stopAllDiskMountBtn");
  if (!card || !listEl) return;

  const items = Array.isArray(list) ? list.filter((x) => x && x.id && (x.mounted || x.connecting)) : [];
  if (items.length === 0) {
    card.classList.add("hidden");
    listEl.innerHTML = "";
    if (countTag) countTag.classList.add("hidden");
    if (stopAllBtn) stopAllBtn.classList.add("hidden");
    return;
  }

  const localOs = getLocalOSClient();
  card.classList.remove("hidden");
  if (iconEl) {
    iconEl.innerHTML = diskMountSvgIcon(15);
  }
  if (countTag) {
    countTag.textContent = `${items.length} 项`;
    countTag.classList.remove("hidden");
  }
  if (stopAllBtn) {
    stopAllBtn.classList.toggle("hidden", items.length === 0);
  }
  applyActiveDiskMountCollapseUI();

  listEl.innerHTML = "";
  items.forEach((m) => {
    const row = document.createElement("div");
    row.className = "active-pf-item";

    const meta = document.createElement("div");
    meta.className = "active-pf-meta";

    const topRow = document.createElement("div");
    topRow.className = "utility-title-row";
    const dot = document.createElement("span");
    dot.className = `dot ${m.mounted && m.connected ? "dot-success" : (m.connecting || m.mounted ? "dot-warn" : "dot-danger")}`;
    topRow.appendChild(dot);

    const nameSpan = document.createElement("span");
    nameSpan.className = "active-remote-session-name";
    nameSpan.textContent = m.name ? `${m.peerName || m.peerId} · ${m.name}` : (m.peerName || m.peerId);
    topRow.appendChild(nameSpan);

    const statusTag = document.createElement("span");
    statusTag.className = `tag ${m.mounted && m.connected ? "tag-info" : ""}`;
    if (m.mounted && m.connected) {
      statusTag.textContent = m.modeLabel || "已挂载";
    } else if (m.mounted && !m.connected) {
      statusTag.textContent = "重连中";
    } else {
      statusTag.textContent = "连接中";
    }
    topRow.appendChild(statusTag);

    const subRow = document.createElement("div");
    subRow.className = "switch-sub mono-small";
    const prof = findRemoteProfileById(m.peerId);
    const mpDisplay = m.mountPoint || (localOs === "windows" ? "自动盘符" : "默认目录");
    const permTxt = m.readOnly ? "只读" : "读写";
    const rttTxt = m.mounted && m.connected && m.rttMs > 0 ? ` · ${Math.round(m.rttMs)}ms` : "";
    if (m.error) {
      subRow.classList.add("is-error");
      subRow.textContent = `${m.error} · ${mpDisplay}`;
    } else {
      subRow.textContent = `${formatMountRemoteDisplay(m, prof)} → ${mpDisplay} · ${permTxt}${rttTxt}`;
    }

    meta.appendChild(topRow);
    meta.appendChild(subRow);

    const actions = document.createElement("div");
    actions.className = "btn-row";

    const manageBtn = document.createElement("button");
    manageBtn.type = "button";
    manageBtn.className = "btn btn-xs btn-outline";
    manageBtn.textContent = "管理";
    manageBtn.onclick = () => {
      const targetProf = findRemoteProfileById(m.peerId);
      if (targetProf) openDiskMountModal(targetProf);
    };
    actions.appendChild(manageBtn);

    const stopBtn = document.createElement("button");
    stopBtn.type = "button";
    stopBtn.className = "btn btn-xs btn-danger-outline";
    stopBtn.textContent = "卸载";
    stopBtn.onclick = async () => {
      stopBtn.disabled = true;
      try {
        const next = await appApi().StopDesktopMountRule(m.peerId, m.id);
        currentClientSnap = next;
        renderRemoteClientUI(next);
        showToast(`已卸载 ${m.peerName || "设备"}${mpDisplay ? ` (${mpDisplay})` : ""}`);
      } catch (err) {
        showToast(`卸载失败：${err?.message || err}`, true);
      } finally {
        stopBtn.disabled = false;
      }
    };
    actions.appendChild(stopBtn);

    row.appendChild(meta);
    row.appendChild(actions);
    listEl.appendChild(row);
  });
}

function renderRemoteHostList(profiles, sessionsOrSession, hostStatuses = {}, wallpapers = {}) {
  const activeSessions = Array.isArray(sessionsOrSession)
    ? sessionsOrSession.filter((s) => s && s.active)
    : (sessionsOrSession?.active ? [sessionsOrSession] : []);
  const activeIdSet = new Set(activeSessions.map((s) => s.profileId || ""));
  const authClients = currentSnapshot?.authorizedClients || [];
  const { matchedByProfileId } = computeUnifiedClientMatches(profiles || [], authClients);
  const controlledPeerByProfileId = new Map();
  (profiles || []).forEach((p) => {
    if (!p?.id) return;
    const controlled = findActiveControlledFilePeerForProfile(p, matchedByProfileId.get(p.id) || null);
    if (controlled) {
      controlledPeerByProfileId.set(p.id, controlled);
    }
  });
  const renderKey = JSON.stringify({
    profiles: profiles || [],
    activeIds: Array.from(activeIdSet).sort(),
    hostStatuses: hostStatuses || {},
    wallpapers: wallpapers || {},
    authPerms: Array.from(matchedByProfileId.entries()).map(([pid, a]) => `${pid}:${Boolean(a.controlDenied)}:${Boolean(a.idleAccessDenied)}`),
    controlledPeers: Array.from(controlledPeerByProfileId.entries()).map(([pid, fp]) => `${pid}:${fp.peerId || ""}:${fp.fingerprint || ""}`).sort(),
  });
  if (renderKey === lastRemoteHostsRenderKey) {
    return;
  }
  lastRemoteHostsRenderKey = renderKey;
  const listEl = document.getElementById("remoteHostList");
  listEl.innerHTML = "";
  if (profiles.length === 0) {
    const empty = document.createElement("div");
    empty.className = "empty-clients";
    empty.innerHTML = `
      <div class="empty-clients-title">暂无设备</div>
      <div class="muted">点击右上角「+ 添加设备」，扫码或输入配对码即可完成双向绑定。</div>
    `;
    listEl.appendChild(empty);
    return;
  }

  const enriched = profiles.map((p) => {
    const st = hostStatuses[p.id] || null;
    const isActiveHost = activeIdSet.has(p.id);
    const isProbed = Boolean(st?.probed || isActiveHost);
    const isOnline = Boolean(isActiveHost || st?.online);
    const isOffline = isProbed && !isOnline;
    return { p, st, isActiveHost, isProbed, isOnline, isOffline };
  });

  const onlineGroup = [];
  const offlineGroup = [];
  enriched.forEach((item) => {
    if (item.isOffline) {
      offlineGroup.push(item);
    } else {
      onlineGroup.push(item);
    }
  });
  onlineGroup.sort((a, b) => {
    if (a.isActiveHost !== b.isActiveHost) return a.isActiveHost ? -1 : 1;
    if (a.isOnline !== b.isOnline) return a.isOnline ? -1 : 1;
    return 0;
  });

  const appendCard = (item) => {
    const { p, st, isActiveHost, isOnline, isOffline } = item;
    const controlledFilePeer = controlledPeerByProfileId.get(p.id) || null;
    const dropCheck = canProfileAcceptQuickDrop(p, st, isActiveHost, isOffline, controlledFilePeer);

    const row = document.createElement("div");
    row.className = `device-card wails-drop-zone${isActiveHost ? " is-active" : ""}${isOffline ? " is-offline" : ""}`;
    row.dataset.profileId = p.id;
    row.dataset.canQuickDrop = dropCheck.ok ? "1" : "0";
    row.dataset.quickDropBlockReason = dropCheck.reason || "";
    row.onclick = () => {
      if (pendingDockOpenPaths.length > 0) {
        if (row.dataset.canQuickDrop === "0") {
          showToast(row.dataset.quickDropBlockReason || "当前设备不支持快速发送", true);
          return;
        }
        const filesToSend = [...pendingDockOpenPaths];
        clearPendingDockOpenFiles();
        void triggerQuickSendDrop(p.id, filesToSend);
        return;
      }
      openDeviceDetailCardModal(p);
    };

    const leftWrap = document.createElement("div");
    leftWrap.className = "device-card-left";

    const thumbWrap = document.createElement("div");
    thumbWrap.className = "device-thumb-wrap";
    const thumbBg = document.createElement("img");
    thumbBg.className = "device-thumb-bg";
    thumbBg.alt = "";
    thumbBg.draggable = false;
    thumbBg.setAttribute("aria-hidden", "true");
    thumbWrap.appendChild(thumbBg);
    const thumbImg = document.createElement("img");
    thumbImg.className = "device-thumb-img";
    thumbImg.alt = p.name || "桌面预览";
    thumbImg.draggable = false;
    thumbWrap.appendChild(thumbImg);
    const isHeadless = isProfileHeadless(p, st);
    thumbWrap.classList.toggle("is-headless", isHeadless);
    applyWallpaperThumbnailMedia(
      thumbWrap,
      thumbImg,
      thumbBg,
      isHeadless ? "" : wallpapers[p.id],
      isHeadless ? DEFAULT_HEADLESS_WALLPAPER_URL : DEFAULT_WIN_WALLPAPER_URL
    );

    if (isOnline) {
      const pill = document.createElement("span");
      pill.className = "device-status-pill is-online";
      pill.innerHTML = `<span class="dot dot-success"></span><span>在线</span>`;
      thumbWrap.appendChild(pill);
    }
    leftWrap.appendChild(thumbWrap);

    const info = document.createElement("div");
    info.className = "client-info-col";

    const titleRow = document.createElement("div");
    titleRow.className = "client-title-row";

    const effHostOS = resolveProfileHostOS(p, st);
    const osBadge = document.createElement("span");
    osBadge.className = `device-os-badge${hostOsBadgeClassSuffix(effHostOS)}`;
    osBadge.innerHTML = hostOsSvgIcon(effHostOS, 11);

    const nameEl = document.createElement("span");
    nameEl.className = "client-name";
    nameEl.textContent = p.name || hostOsDisplayName(effHostOS);
    titleRow.appendChild(nameEl);

    if (isActiveHost) {
      const liveTag = document.createElement("span");
      liveTag.className = "tag tag-success tag-icon-only";
      liveTag.title = "远控连接中";
      liveTag.setAttribute("aria-label", "远控连接中");
      liveTag.innerHTML = controlledSvgIcon(13);
      titleRow.appendChild(liveTag);
    }
    const pfActiveForRow = findStandalonePortForward(p.id);
    if (pfActiveForRow) {
      const pfTag = document.createElement("span");
      pfTag.className = "tag tag-info tag-icon-only";
      pfTag.title = "端口映射运行中";
      pfTag.setAttribute("aria-label", "端口映射运行中");
      pfTag.innerHTML = portForwardSvgIcon(13);
      titleRow.appendChild(pfTag);
    }
    if (!isActiveHost && isOnline) {
      const visibleCtrls = visibleControllersForHost(st?.activeControllers, currentClientSnap?.localFingerprint || "", isActiveHost);
      const badgeText = formatControlledBadge(visibleCtrls, currentClientSnap?.localFingerprint || "");
      if (badgeText) {
        const ctrlTag = document.createElement("span");
        ctrlTag.className = "tag tag-controlled";
        const iconSpan = document.createElement("span");
        iconSpan.style.display = "inline-flex";
        iconSpan.style.alignItems = "center";
        iconSpan.innerHTML = controlledSvgIcon(12);
        const txtSpan = document.createElement("span");
        txtSpan.textContent = badgeText;
        ctrlTag.appendChild(iconSpan);
        ctrlTag.appendChild(txtSpan);
        titleRow.appendChild(ctrlTag);
      }
    }

    const meta = document.createElement("div");
    meta.className = "client-meta";
    meta.appendChild(osBadge);
    const metaText = document.createElement("span");
    metaText.className = "muted";
    metaText.textContent = formatDeviceListSummary(p, st, isOnline, isOffline);
    meta.appendChild(metaText);

    info.appendChild(titleRow);
    info.appendChild(meta);
    leftWrap.appendChild(info);

    const chevron = document.createElement("span");
    chevron.className = "device-row-chevron";
    chevron.setAttribute("aria-hidden", "true");
    chevron.innerHTML = `<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round"><polyline points="9 18 15 12 9 6"></polyline></svg>`;

    const dropPill = document.createElement("span");
    dropPill.className = `device-drop-pill${dropCheck.ok ? "" : " is-blocked"}`;
    dropPill.textContent = dropCheck.ok ? "松手发送至下载" : (dropCheck.reason || "暂不可快速发送");

    const quickSendPill = document.createElement("div");
    quickSendPill.className = "device-quick-send-pill";
    const quickSendLabel = document.createElement("span");
    quickSendLabel.className = "device-quick-send-label";
    const quickSendCancelBtn = document.createElement("button");
    quickSendCancelBtn.type = "button";
    quickSendCancelBtn.className = "device-quick-send-cancel hidden";
    quickSendCancelBtn.title = "取消发送";
    quickSendCancelBtn.textContent = "×";
    quickSendCancelBtn.addEventListener("click", (ev) => {
      ev.stopPropagation();
      void cancelQuickSendForProfile(p.id);
    });
    quickSendPill.appendChild(quickSendLabel);
    quickSendPill.appendChild(quickSendCancelBtn);

    const quickSendTrack = document.createElement("div");
    quickSendTrack.className = "device-quick-send-track";
    const quickSendFill = document.createElement("div");
    quickSendFill.className = "device-quick-send-fill";
    quickSendTrack.appendChild(quickSendFill);

    row.appendChild(leftWrap);
    row.appendChild(dropPill);
    row.appendChild(quickSendPill);
    row.appendChild(chevron);
    row.appendChild(quickSendTrack);
    syncQuickSendCardVisual(row, p.id);
    listEl.appendChild(row);
  };

  if (onlineGroup.length > 0) {
    const hdr = document.createElement("div");
    hdr.className = "device-group-header";
    hdr.textContent = `在线设备 ${onlineGroup.filter((x) => x.isOnline).length || onlineGroup.length}`;
    listEl.appendChild(hdr);
    onlineGroup.forEach(appendCard);
  }

  if (offlineGroup.length > 0) {
    const hdr = document.createElement("div");
    hdr.className = "device-group-header is-offline";
    hdr.textContent = `离线设备 ${offlineGroup.length}`;
    listEl.appendChild(hdr);
    offlineGroup.forEach(appendCard);
  }
}

function setAddDeviceTab(tab) {
  addDeviceTab = tab === "my-code" ? "my-code" : "add-peer";
  document.querySelector("#pairRemoteModal .modal-card-pair")?.classList.toggle("is-my-code", addDeviceTab === "my-code");
  document.querySelectorAll("#addDeviceTabChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.addtab === addDeviceTab);
  });
  document.getElementById("pairAddPeerSection")?.classList.toggle("hidden", addDeviceTab !== "add-peer");
  document.getElementById("pairAddPeerFooter")?.classList.toggle("hidden", addDeviceTab !== "add-peer");
  document.getElementById("pairMyCodeSection")?.classList.toggle("hidden", addDeviceTab !== "my-code");
  document.getElementById("pairMyCodeFooter")?.classList.toggle("hidden", addDeviceTab !== "my-code");
  if (addDeviceTab === "my-code") {
    const hostReady = Boolean(currentSnapshot?.pipeConnected && currentSnapshot?.hostRunning);
    const tip = document.getElementById("pairingHostUnavailableTip");
    if (tip) tip.classList.toggle("hidden", hostReady);
    document.getElementById("pairingCard")?.classList.toggle("hidden", !hostReady);
    if (hostReady && !pairingOpen) {
      void triggerStartPairing();
    }
  } else {
    stopPairingPolling();
  }
}

function setPairRemoteMode(mode) {
  pairRemoteMode = mode === "qr" ? "qr" : "pin";
  document.querySelectorAll("#pairModeChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.mode === pairRemoteMode);
  });
  document.getElementById("pairPinSection").classList.toggle("hidden", pairRemoteMode !== "pin");
  document.getElementById("pairQrSection").classList.toggle("hidden", pairRemoteMode !== "qr");
  document.getElementById("pairRemoteErrorBanner").classList.add("hidden");
}

function openPairRemoteModal(initialTab = "add-peer") {
  setPairRemoteMode("pin");
  document.getElementById("pairDeviceNameInput").value = currentClientSnap?.localDeviceName || "";
  document.getElementById("pairPinInput").value = "";
  document.getElementById("pairQrInput").value = "";
  const allowToggle = document.getElementById("pairAllowControlMeToggle");
  if (allowToggle) allowToggle.checked = false;

  if (Array.isArray(currentClientSnap?.relayPool)) {
    currentRelayPool = currentClientSnap.relayPool;
  }
  const defIds = Array.isArray(currentClientSnap?.defaultPairRelayIds) && currentClientSnap.defaultPairRelayIds.length > 0
    ? currentClientSnap.defaultPairRelayIds
    : currentRelayPool.map((e) => e.id);
  const validSet = new Set(currentRelayPool.map((e) => e.id));
  selectedPairRelayIds = defIds.filter((id) => validSet.has(id));

  document.getElementById("pairServerInput").value = "";
  document.getElementById("pairPortInput").value = "34880";
  const pairPeerHintEl = document.getElementById("pairPeerHintInput");
  if (pairPeerHintEl) pairPeerHintEl.value = "";
  document.getElementById("pairServerRow").classList.add("hidden");
  document.getElementById("pairToggleServerBtn").textContent = "临时补充其他中转地址";
  refreshAllRelaySelectors();
  updatePairServerSummaryHint();

  document.getElementById("pairRemoteStatusBanner").classList.add("hidden");
  document.getElementById("pairRemoteErrorBanner").classList.add("hidden");
  setAddDeviceTab(initialTab);
  document.getElementById("pairRemoteModal").classList.remove("hidden");
  if (addDeviceTab === "add-peer") {
    setTimeout(() => document.getElementById("pairPinInput").focus(), 40);
  }
}

function closePairRemoteModal() {
  if (pairRemoteInFlight) return;
  stopPairingPolling();
  document.getElementById("pairRemoteModal").classList.add("hidden");
}

const REMOTE_EDITOR_SECTION_TITLES = {
  DISPLAY: "显示画质",
  INPUT: "键鼠触控",
  SECURITY: "安全隐私",
  NETWORK: "网络线路",
  P2P: "P2P 设置",
  AUDIO: "声音设置",
  MORE: "更多设置",
};

function resolveRemoteEditorSubtitle(
  sectionKey,
  { isHeadless, isAndroidTarget, isMacTarget, isLinuxTarget, isStream, isStreamOnlyTarget }
) {
  switch (sectionKey) {
    case "DISPLAY":
      if (isAndroidTarget) return "分辨率、帧率与串流画质配置";
      return isStream ? "虚拟屏、分辨率、帧率与串流编码配置" : "显示模式、分辨率与缩放配置";
    case "INPUT":
      return "键盘快捷键拦截与输入行为配置";
    case "SECURITY":
      if (isHeadless || isAndroidTarget) return "连接前验证与隧道安全凭据配置";
      return isStream ? "连接验证、隐私屏、锁屏与隧道安全凭据" : "连接验证、RDP 登录凭据与隧道安全凭据";
    case "NETWORK":
      if (isHeadless) return "传输模式与中转节点配置";
      return isStreamOnlyTarget ? "传输模式、自动切中继与中转节点配置" : "远控协议、传输模式与中转节点配置";
    case "P2P":
      return "后台连接预热策略与 NAT 穿透打洞能力配置";
    case "AUDIO":
      if (!isStreamOnlyTarget) {
        return isStream
          ? "音频重定向、播放音量与麦克风编码配置"
          : "音频重定向、播放音量与麦克风重定向配置";
      }
      return "音频重定向、播放音量与失焦静音配置";
    case "MORE":
      return isHeadless ? "设备备注名称配置" : "设备备注名称与剪贴板同步配置";
    default:
      if (isHeadless) return "无桌面模式 · 隧道凭据与网络传输配置";
      if (isAndroidTarget) return "隧道凭据与 Android 屏幕共享串流配置";
      if (isMacTarget || isLinuxTarget) return "隧道凭据、显示参数与串流配置";
      return "隧道凭据、RDP 登录信息与显示配置";
  }
}

function clampAudioVolumeJS(raw) {
  const n = Number(raw);
  if (!Number.isFinite(n)) return 100;
  return Math.max(0, Math.min(100, Math.round(n)));
}

function normalizeMicCodecJS(raw) {
  return String(raw || "").trim().toLowerCase() === "opus" ? "opus" : "pcm";
}

function normalizeRemoteVideoEncoderValue(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (!s || s === "auto" || s === "hw" || s === "hardware" || s === "gpu") return "";
  if (s === "cpu" || s === "sw" || s === "software") return "cpu";
  if (s === "nvidia" || s === "nvenc" || s === "gpu:nvidia") return "gpu:nvidia";
  if (s === "intel" || s === "qsv" || s === "quicksync" || s === "gpu:intel") return "gpu:intel";
  if (s === "amd" || s === "amf" || s === "radeon" || s === "gpu:amd") return "gpu:amd";
  if (s === "qualcomm" || s === "adreno" || s === "qcom" || s === "gpu:qualcomm") return "gpu:qualcomm";
  if (s === "vaapi" || s === "gpu:vaapi") return "gpu:vaapi";
  if (/^gpu:[a-z0-9_-]{1,32}$/.test(s)) return s;
  return "";
}

function getRemoteEncoderOptionItems(caps, selectedEncoder) {
  const hwList = Array.isArray(caps?.hardwareEncoders) ? caps.hardwareEncoders : [];
  const detected = Boolean(caps?.detected);
  const normSelected = normalizeRemoteVideoEncoderValue(selectedEncoder);
  let effective = normSelected;
  if (detected && hwList.length === 0) {
    effective = "cpu";
  } else if (detected && hwList.length === 1 && normSelected === hwList[0].id) {
    effective = "";
  }
  const items = [];
  if (detected && hwList.length === 0) {
    items.push({ value: "", label: "显卡优先（无可用显卡）", disabled: true });
    items.push({ value: "cpu", label: "CPU 软件编码", disabled: false });
  } else if (detected && hwList.length === 1) {
    const hw = hwList[0];
    const gpuLabel = hw.adapterName || hw.encoderName || hw.vendor || "硬件显卡";
    items.push({ value: "", label: `显卡优先 (${gpuLabel})`, disabled: false });
    items.push({ value: "cpu", label: "CPU 软件编码", disabled: false });
  } else if (detected && hwList.length >= 2) {
    items.push({ value: "", label: "硬件编码优先", disabled: false });
    hwList.forEach((hw) => {
      items.push({
        value: hw.id,
        label: hw.adapterName || hw.encoderName || hw.id,
        disabled: false,
      });
    });
    items.push({ value: "cpu", label: "CPU 软件编码", disabled: false });
  } else {
    items.push({ value: "", label: "硬件编码优先", disabled: false });
    items.push({ value: "cpu", label: "CPU 软件编码", disabled: false });
  }
  if (effective && !items.some((it) => it.value === effective)) {
    items.push({ value: effective, label: `${effective}（当前设置）`, disabled: false });
  }
  let sub = "优先使用屏幕所在显卡硬件编码，不可用时自动回退 CPU";
  if (detected && hwList.length === 0) {
    sub = "未检测到可用硬件编码器";
  } else if (effective === "cpu") {
    sub = "强制使用 CPU 软件编码";
  } else if (effective.startsWith("gpu:")) {
    const matched = hwList.find((h) => h.id === effective);
    const gpuName = matched?.adapterName || matched?.encoderName || effective.slice(4).toUpperCase();
    sub = `指定使用 ${gpuName} 硬件编码`;
  }
  return { items, effective, sub };
}

function renderRemoteEncoderChips() {
  const field = document.getElementById("reStreamEncoderField");
  const container = document.getElementById("reStreamEncoderChips");
  const subEl = document.getElementById("reStreamEncoderSub");
  if (!field || !container) return;
  const supportsEncoderSelect = editorState.hostOS === "windows" || editorState.hostOS === "linux" || (!editorState.hostOS && editorState.sessionProtocol === "DIRECT_STREAM");
  const show = editorState.sessionProtocol === "DIRECT_STREAM" && supportsEncoderSelect;
  field.classList.toggle("hidden", !show);
  if (!show) return;

  const { items, effective, sub } = getRemoteEncoderOptionItems(editorState.hostVideoEncoders, editorState.videoEncoder);
  editorState.videoEncoder = effective;
  if (subEl) subEl.textContent = sub;

  container.innerHTML = "";
  items.forEach((it) => {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "chip" + (it.value === effective ? " selected" : "");
    btn.dataset.val = it.value;
    btn.textContent = it.label;
    btn.disabled = Boolean(it.disabled);
    if (it.disabled) btn.title = "当前被控端未检测到可用显卡硬件编码器";
    btn.onclick = () => {
      if (it.disabled) return;
      editorState.videoEncoder = it.value;
      syncRemoteEditorUI();
    };
    container.appendChild(btn);
  });
}

function openRemoteEditorModal(existingProfile = null, sectionKey = "ALL") {
  const isNew = !existingProfile;
  const p = existingProfile || {
    id: "",
    name: "",
    host: "",
    port: 3389,
    streamPort: 34890,
    username: "",
    password: "",
    unlockPassword: "",
    domain: "",
    sessionProtocol: "RDP",
    transportMode: "P2P_FIRST",
    autoSwitchRelay: true,
    aggressivePunch: true,
    idlePrewarmMode: "light",
    punchStrength: "aggressive",
    tunnelServer: currentClientSnap?.suggestedServer || currentSnapshot?.config?.serverAddr || "",
    relayServers: currentSnapshot?.config?.relayServers || null,
    tunnelPort: 34880,
    tunnelRoom: "win-pc",
    tunnelToken: "",
    tunnelServerToken: "",
    peerCertFingerprint: "",
    fullscreen: true,
    width: 0,
    height: 0,
    scalePercent: 0,
    linuxScaleMode: "proportional",
    redirectAudio: true,
    audioVolume: 100,
    microphoneCodec: "pcm",
    showMicFloatingButton: false,
    muteWhenUnfocused: false,
    redirectClipboard: true,
    dynamicResolution: true,
    interceptSystemKeys: true,
    streamFps: 60,
    targetBitrateMbps: 0,
    preferHevc: true,
    useVirtualDisplay: true,
    privacyScreen: false,
    autoUnlockWindows: true,
    lockOnDisconnect: false,
    blockHostInput: false,
    androidKeepUnlocked: false,
    androidDimScreen: false,
    androidBottomNav: false,
  };

  const liveSt = currentClientSnap?.hostStatuses?.[p.id];
  const resolvedHostOS = resolveProfileHostOS(p, liveSt);
  const isHeadlessTarget = isProfileHeadless(p, liveSt);
  const fallbackHostName = hostOsDisplayName(resolvedHostOS);
  editingRemoteProfileId = p.id || "";
  editingRemoteSection = isNew || !REMOTE_EDITOR_SECTION_TITLES[sectionKey] ? "ALL" : sectionKey;
  const edTitleEl = document.getElementById("remoteEditorTitle");
  if (isNew) {
    edTitleEl.textContent = "手动添加远端设备";
  } else if (editingRemoteSection !== "ALL") {
    edTitleEl.textContent = `${REMOTE_EDITOR_SECTION_TITLES[editingRemoteSection]} · ${p.name || p.tunnelRoom || fallbackHostName}`;
  } else {
    edTitleEl.textContent = `编辑配置 · ${p.name || fallbackHostName}`;
  }
  const delBtn = document.getElementById("remoteEditorDeleteBtn");
  const edHint = document.getElementById("remoteEditorHint");
  if (delBtn) delBtn.classList.toggle("hidden", isNew || editingRemoteSection !== "ALL");
  if (edHint) edHint.classList.toggle("hidden", !isNew);
  document.getElementById("reNameInput").value = p.name || "";
  document.getElementById("reUsernameInput").value = p.username || "";
  document.getElementById("reDomainInput").value = p.domain || "";
  document.getElementById("rePasswordInput").value = p.password || "";
  document.getElementById("rePasswordInput").type = "password";
  document.getElementById("reTogglePassBtn").textContent = "显示";
  document.getElementById("reUnlockPasswordInput").value = p.unlockPassword || "";
  document.getElementById("reUnlockPasswordInput").type = "password";
  document.getElementById("reToggleUnlockPassBtn").textContent = "显示";

  const localControllerOS = String(currentSnapshot?.hostOs || "").toLowerCase();
  const isLocalStreamOnlyController = localControllerOS === "darwin" || localControllerOS === "linux";
  const initialIsStream = isLocalStreamOnlyController || isHeadlessTarget || resolvedHostOS === "darwin" || resolvedHostOS === "linux" || resolvedHostOS === "android" || p.sessionProtocol === "DIRECT_STREAM";
  const liveScreenW = Number(liveSt?.screenWidth || p.hostScreenWidth) || 0;
  const liveScreenH = Number(liveSt?.screenHeight || p.hostScreenHeight) || 0;
  editorState = {
    hostOS: resolvedHostOS,
    isHeadless: isHeadlessTarget,
    hostScreenWidth: liveScreenW,
    hostScreenHeight: liveScreenH,
    androidResolutionMode: normalizeAndroidResModeJS(p.androidResolutionMode),
    linuxScaleMode: normalizeLinuxScaleModeJS(p.linuxScaleMode),
    androidKeepUnlocked: resolvedHostOS === "android" && Boolean(p.androidKeepUnlocked),
    androidDimScreen: resolvedHostOS === "android" && Boolean(p.androidDimScreen),
    androidBottomNav: resolvedHostOS === "android" && Boolean(p.androidBottomNav),
    idlePrewarmMode: (() => {
      const v = String(p.idlePrewarmMode || "").toLowerCase();
      if (v === "off" || v === "full") return v;
      return "lan";
    })(),
    punchStrength: (() => {
      const v = String(p.punchStrength || "").toLowerCase();
      if (v === "auto" || v === "gentle" || v === "aggressive") return v;
      if (v === "standard") return "gentle";
      return p.aggressivePunch === false ? "gentle" : "auto";
    })(),
    sessionProtocol: initialIsStream ? "DIRECT_STREAM" : "RDP",
    transportMode: (initialIsStream && p.transportMode === "DIRECT_TCP") ? "P2P_FIRST" : (p.transportMode || "P2P_FIRST"),
    fullscreen: p.fullscreen !== false,
    width: Number(p.width) || 0,
    height: Number(p.height) || 0,
    scalePercent: Number(p.scalePercent) || 0,
    streamFps: Number(p.streamFps) || 60,
    targetBitrateMbps: Number(p.targetBitrateMbps) || 0,
    audioVolume: p.audioVolume === undefined || p.audioVolume === null ? 100 : clampAudioVolumeJS(p.audioVolume),
    microphoneCodec: normalizeMicCodecJS(p.microphoneCodec),
    preferHevc: p.preferHevc !== false,
    videoEncoder: normalizeRemoteVideoEncoderValue(p.videoEncoder),
    hostVideoEncoders: (liveSt?.hostVideoEncoders?.detected ? liveSt.hostVideoEncoders : null) || (p.hostVideoEncoders?.detected ? p.hostVideoEncoders : null),
    rdpPort: Number(p.port) || 3389,
    streamPort: Number(p.streamPort) || 34890,
    tunnelAdvOpen: isNew || !(p.peerCertFingerprint && p.tunnelToken),
  };

  document.getElementById("reAutoSwitchCheck").checked = p.autoSwitchRelay !== false;
  if (Array.isArray(currentClientSnap?.relayPool)) {
    currentRelayPool = currentClientSnap.relayPool;
  }
  if (isNew) {
    const defIds = Array.isArray(currentClientSnap?.defaultPairRelayIds) && currentClientSnap.defaultPairRelayIds.length > 0
      ? currentClientSnap.defaultPairRelayIds
      : currentRelayPool.map((e) => e.id);
    const validSet = new Set(currentRelayPool.map((e) => e.id));
    selectedReRelayIds = defIds.filter((id) => validSet.has(id));
  } else {
    selectedReRelayIds = resolveMatchedPoolIDsFromProfile(p, currentRelayPool);
  }
  refreshAllRelaySelectors();
  document.getElementById("reTunnelRoomInput").value = p.tunnelRoom || "win-pc";
  document.getElementById("reTunnelTokenInput").value = p.tunnelToken || "";
  document.getElementById("rePeerFpInput").value = p.peerCertFingerprint || "";
  const cleanInitialHost =
    editorState.transportMode !== "DIRECT_TCP" &&
    isHostMirroringTunnelServer(p.host, p.tunnelServer, p.tunnelPort)
      ? ""
      : (p.host || "");
  document.getElementById("reHostInput").value = cleanInitialHost;
  document.getElementById("rePortInput").value = String(
    editorState.sessionProtocol === "DIRECT_STREAM" ? editorState.streamPort : editorState.rdpPort
  );

  document.getElementById("reDynResCheck").checked = p.dynamicResolution !== false;
  document.getElementById("reInterceptKeysCheck").checked = p.interceptSystemKeys !== false;
  document.getElementById("reAudioCheck").checked = p.redirectAudio !== false;
  const volSlider = document.getElementById("reAudioVolumeSlider");
  if (volSlider) volSlider.value = String(editorState.audioVolume);
  const muteUnfocusedChk = document.getElementById("reMuteWhenUnfocusedCheck");
  if (muteUnfocusedChk) muteUnfocusedChk.checked = Boolean(p.muteWhenUnfocused);
  document.getElementById("reMicrophoneCheck").checked = p.redirectMicrophone === true;
  const showMicFloatingChk = document.getElementById("reShowMicFloatingCheck");
  if (showMicFloatingChk) showMicFloatingChk.checked = p.showMicFloatingButton === true;
  document.getElementById("reClipCheck").checked = p.redirectClipboard !== false;
  document.getElementById("reVirtualDisplayCheck").checked = p.useVirtualDisplay !== false;
  document.getElementById("rePrivacyScreenCheck").checked = Boolean(p.privacyScreen) && (p.useVirtualDisplay !== false);
  document.getElementById("reAutoUnlockCheck").checked = p.autoUnlockWindows !== false;
  document.getElementById("reLockOnDisconnectCheck").checked = Boolean(p.lockOnDisconnect);
  const reqAuthChk = document.getElementById("reRequireAuthCheck");
  if (reqAuthChk) reqAuthChk.checked = Boolean(p.requireAuthBeforeConnect);
  document.getElementById("reBlockHostInputCheck").checked = Boolean(p.blockHostInput);

  reControlledExpanded = true;
  kickingSessionId = "";
  syncRemoteEditorUI();
  if (editingRemoteSection === "ALL") {
    renderControlledStatusPanel(isNew ? "" : p.id, "re");
  } else {
    document.getElementById("reControlledPanel")?.classList.add("hidden");
  }
  const scrollBox = document.querySelector("#remoteEditorModal .modal-scroll");
  if (scrollBox) scrollBox.scrollTop = 0;
  document.getElementById("remoteEditorModal").classList.remove("hidden");
}

function closeRemoteEditorModal() {
  const detailOpen = !document.getElementById("deviceDetailModal")?.classList.contains("hidden");
  if (!detailOpen) {
    stopControlledElapsedTimer();
    kickingSessionId = "";
  }
  editingRemoteSection = "ALL";
  document.getElementById("remoteEditorModal").classList.add("hidden");
}

function applyRemoteEditorSectionScope(sectionKey, isStream, isHeadless = false) {
  const modal = document.getElementById("remoteEditorModal");
  const scrollBox = modal?.querySelector(".modal-scroll");
  if (!modal || !scrollBox) return;

  let rdpNotice = document.getElementById("reSecurityRdpNotice");
  let p2pNotice = document.getElementById("reP2PModeNotice");
  if (sectionKey === "ALL" || !REMOTE_EDITOR_SECTION_TITLES[sectionKey]) {
    modal.querySelectorAll(".section-filtered-out").forEach((el) => {
      el.classList.remove("section-filtered-out");
    });
    if (rdpNotice) rdpNotice.classList.add("section-filtered-out");
    if (p2pNotice) p2pNotice.classList.add("section-filtered-out");
    return;
  }

  const allowed = new Set();
  const allow = (el) => {
    if (el) allowed.add(el);
  };
  if (sectionKey === "DISPLAY") {
    allow(document.getElementById("reVirtualDisplayRow"));
    allow(document.getElementById("reDisplayModeChips")?.closest(".field"));
    allow(document.getElementById("reResolutionChips")?.closest(".field"));
    allow(document.getElementById("reScaleChips")?.closest(".field"));
    allow(document.getElementById("reLinuxScaleModeField"));
    allow(document.getElementById("reStreamQualitySection"));
    allow(document.getElementById("reDynResRow"));
  } else if (sectionKey === "INPUT") {
    allow(document.getElementById("reInterceptKeysCheck")?.closest(".switch-row"));
  } else if (sectionKey === "SECURITY") {
    const isDirectTcp = !isStream && !isHeadless && editorState.transportMode === "DIRECT_TCP";
    allow(document.getElementById("reRequireAuthRow"));
    if (!isHeadless) {
      allow(document.getElementById("reStreamBehaviorSection"));
      if (!isStream) {
        if (!rdpNotice) {
          rdpNotice = document.createElement("div");
          rdpNotice.id = "reSecurityRdpNotice";
          rdpNotice.className = "inline-banner warn";
          rdpNotice.textContent = "隐私屏、锁屏自动解锁、断开后自动锁屏及阻止被控端输入仅在「视频串流」模式下生效。";
          scrollBox.prepend(rdpNotice);
        }
        rdpNotice.classList.remove("hidden");
        allow(rdpNotice);
        allow(document.getElementById("reRdpCredSection"));
      }
    }
    if (!isDirectTcp) {
      allow(document.getElementById("reTunnelSection"));
    }
  } else if (sectionKey === "NETWORK") {
    if (!isHeadless) {
      allow(document.getElementById("reProtocolChips")?.closest(".field"));
    }
    allow(document.getElementById("reTransportChips")?.closest(".field"));
    allow(document.getElementById("reAutoSwitchRow"));
    if (!isHeadless) {
      allow(document.getElementById("reDirectTcpSection"));
    }
    allow(document.getElementById("reRelaySection"));
  } else if (sectionKey === "P2P") {
    if (editorState.transportMode !== "P2P_FIRST") {
      if (!p2pNotice) {
        p2pNotice = document.createElement("div");
        p2pNotice.id = "reP2PModeNotice";
        p2pNotice.className = "inline-banner warn";
        scrollBox.prepend(p2pNotice);
      }
      const modeLabel = editorState.transportMode === "RELAY_ONLY" ? "中继模式" : "RDP 直连";
      p2pNotice.textContent = `当前传输模式为「${modeLabel}」，以下 P2P 策略仅在「P2P 直连」模式下生效。`;
      p2pNotice.classList.remove("hidden");
      allow(p2pNotice);
    }
    allow(document.getElementById("reAggressivePunchRow"));
  } else if (sectionKey === "AUDIO") {
    if (!isHeadless) {
      allow(document.getElementById("reAudioCheck")?.closest(".switch-row"));
      allow(document.getElementById("reAudioVolumeField"));
      allow(document.getElementById("reMuteWhenUnfocusedRow"));
      allow(document.getElementById("reMicrophoneRow"));
      allow(document.getElementById("reShowMicFloatingRow"));
      allow(document.getElementById("reMicCodecField"));
    }
  } else if (sectionKey === "MORE") {
    allow(document.getElementById("reNameInput")?.closest(".field"));
    if (!isHeadless) {
      allow(document.getElementById("reClipCheck")?.closest(".switch-row"));
    }
  }

  Array.from(scrollBox.children).forEach((child) => {
    child.classList.toggle("section-filtered-out", !allowed.has(child));
  });
}

function syncRemoteEditorUI() {
  const localControllerOS = String(currentSnapshot?.hostOs || "").toLowerCase();
  const isLocalStreamOnlyController = localControllerOS === "darwin" || localControllerOS === "linux";
  const isHeadless = Boolean(editorState.isHeadless);
  const isMacTarget = editorState.hostOS === "darwin";
  const isLinuxTarget = editorState.hostOS === "linux";
  const isAndroidTarget = editorState.hostOS === "android";
  const isStreamOnlyTarget = isMacTarget || isLinuxTarget || isAndroidTarget || isHeadless;
  if (isStreamOnlyTarget || isLocalStreamOnlyController) {
    editorState.sessionProtocol = "DIRECT_STREAM";
  }
  const isStream = editorState.sessionProtocol === "DIRECT_STREAM";
  if ((isStream || isHeadless) && editorState.transportMode === "DIRECT_TCP") {
    editorState.transportMode = "P2P_FIRST";
  }
  const userBlank = !document.getElementById("reUsernameInput").value.trim();
  const passBlank = !document.getElementById("rePasswordInput").value;
  const unlockPassBlank = !document.getElementById("reUnlockPasswordInput").value;
  const autoUnlock = document.getElementById("reAutoUnlockCheck").checked;
  document.getElementById("reRdpCredSection").classList.toggle("hidden", isHeadless || isStream);
  document.getElementById("reCredHint").classList.toggle("hidden", isHeadless || isStream || !(userBlank || passBlank));
  document.getElementById("reProtocolField")?.classList.toggle("hidden", isHeadless);
  document.getElementById("reVirtualDisplayRow")?.classList.toggle("hidden", isHeadless || !isStream || isAndroidTarget);
  const isNewProfile = !editingRemoteProfileId;
  document.getElementById("reRequireAuthRow")?.classList.toggle("hidden", isNewProfile);
  const reqAuthSub = document.getElementById("reRequireAuthSub");
  if (reqAuthSub) {
    reqAuthSub.textContent = isHeadless
      ? "新建连接（远程终端、双向文件传输、独立端口映射）前验证锁屏密码 / PIN / Windows Hello / Touch ID"
      : "新建连接（远控、终端、双向文件传输、独立端口映射）前验证锁屏密码 / PIN / Windows Hello / Touch ID";
  }
  document.getElementById("rePrivacyScreenRow")?.classList.toggle("hidden", isHeadless || isAndroidTarget);
  document.getElementById("reAutoUnlockRow")?.classList.toggle("hidden", isHeadless || isAndroidTarget);
  document.getElementById("reLockOnDisconnectCheck")?.closest(".switch-row")?.classList.toggle("hidden", isHeadless || isAndroidTarget);
  document.getElementById("reDisplayModeChips")?.closest(".field")?.classList.toggle("hidden", isHeadless);
  document.getElementById("reResolutionChips")?.closest(".field")?.classList.toggle("hidden", isHeadless);
  document.getElementById("reScaleChips")?.closest(".field")?.classList.toggle("hidden", isHeadless || isAndroidTarget);
  document.getElementById("reInterceptKeysCheck")?.closest(".switch-row")?.classList.toggle("hidden", isHeadless);
  document.getElementById("reAudioCheck")?.closest(".switch-row")?.classList.toggle("hidden", isHeadless);
  const audioOn = Boolean(document.getElementById("reAudioCheck")?.checked);
  const audioVolField = document.getElementById("reAudioVolumeField");
  if (audioVolField) audioVolField.classList.toggle("hidden", isHeadless);
  const audioVolSlider = document.getElementById("reAudioVolumeSlider");
  const audioVolVal = document.getElementById("reAudioVolumeValue");
  const clampedVol = clampAudioVolumeJS(editorState.audioVolume);
  editorState.audioVolume = clampedVol;
  if (audioVolSlider) {
    audioVolSlider.value = String(clampedVol);
    audioVolSlider.disabled = !audioOn;
  }
  if (audioVolVal) audioVolVal.textContent = `${clampedVol}%`;
  const muteUnfRow = document.getElementById("reMuteWhenUnfocusedRow");
  const muteUnfSub = document.getElementById("reMuteWhenUnfocusedSub");
  if (muteUnfRow) muteUnfRow.classList.toggle("hidden", isHeadless);
  if (muteUnfSub) {
    muteUnfSub.textContent = audioOn
      ? "切到其他窗口时自动静音此远控窗口"
      : "开启音频重定向后生效；切出窗口时自动静音";
  }
  document.getElementById("reMicrophoneRow").classList.toggle("hidden", isStream || isHeadless);
  const showStreamMicOpts = !isHeadless && isStream && (!editorState.hostOS || editorState.hostOS === "windows" || editorState.hostOS === "linux" || editorState.hostOS === "darwin");
  const showMicFloatingRow = document.getElementById("reShowMicFloatingRow");
  if (showMicFloatingRow) showMicFloatingRow.classList.toggle("hidden", !showStreamMicOpts);
  const micCodecField = document.getElementById("reMicCodecField");
  if (micCodecField) micCodecField.classList.toggle("hidden", !showStreamMicOpts);
  const normMicCodec = normalizeMicCodecJS(editorState.microphoneCodec);
  editorState.microphoneCodec = normMicCodec;
  document.querySelectorAll("#reMicCodecChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.val === normMicCodec);
  });
  const micCodecHint = document.getElementById("reMicCodecHint");
  if (micCodecHint) {
    micCodecHint.textContent = normMicCodec === "opus"
      ? "Opus 压缩，带宽占用更低，适合弱网环境"
      : "PCM 原声，音质更高";
  }
  document.getElementById("reClipCheck")?.closest(".switch-row")?.classList.toggle("hidden", isHeadless);
  document.getElementById("reUnlockPassField").classList.toggle("hidden", isHeadless || isAndroidTarget || !autoUnlock);
  document.getElementById("reStreamUnlockHint").classList.toggle("hidden", isHeadless || isAndroidTarget || !isStream || !(autoUnlock && unlockPassBlank));
  const auTitle = document.getElementById("reAutoUnlockTitle");
  const auSub = document.getElementById("reAutoUnlockSub");
  const auLbl = document.getElementById("reUnlockPassLabel");
  const auInp = document.getElementById("reUnlockPasswordInput");
  const lockSub = document.getElementById("reLockOnDiscSub");
  if (auTitle) auTitle.textContent = isMacTarget ? "连接时自动解锁 Mac" : isLinuxTarget ? "连接时自动解锁 Linux" : "连接时自动解锁 Windows";
  if (auSub) {
    auSub.textContent = isMacTarget
      ? "检测到 Mac 锁屏或开机未登录界面时自动输入下方登录密码解锁"
      : isLinuxTarget
        ? "Linux 自动解锁将在后续版本支持"
        : "检测到锁屏界面时自动输入下方填写的锁屏 PIN / 解锁密码";
  }
  if (auLbl) auLbl.textContent = isMacTarget ? "Mac 登录 / 锁屏密码" : isLinuxTarget ? "Linux 登录密码" : "Windows 锁屏解锁 PIN / 密码";
  if (auInp) auInp.placeholder = isMacTarget ? "填写 Mac 系统登录或锁屏密码" : isLinuxTarget ? "填写 Linux 登录密码" : "填写 Windows Hello PIN 或锁屏密码";
  if (lockSub) {
    lockSub.textContent = isMacTarget
      ? "主动关闭或掉线超时后恢复屏幕并锁定被控端 Mac"
      : isLinuxTarget
        ? "主动关闭或掉线超时后锁定被控端 Linux"
        : "主动关闭或掉线超时后恢复屏幕并锁定被控端 Windows";
  }
  const vddSub = document.getElementById("reVirtualDisplaySub");
  if (vddSub) {
    vddSub.textContent = isMacTarget
      ? "通过 macOS 原生虚拟显示器创建匹配目标比例的 HiDPI 桌面，断开自动销毁"
      : isLinuxTarget
        ? "通过 Mutter RecordVirtual / XRandR 匹配目标分辨率与缩放，断开自动恢复"
        : "创建匹配目标分辨率的虚拟屏幕以 1:1 对齐画面";
  }
  const privSub = document.getElementById("rePrivacyScreenSub");
  if (privSub) {
    privSub.textContent = isMacTarget
      ? "串流时黑色遮罩覆盖 Mac 物理屏幕并锁住光标，断开自动恢复（需开启虚拟显示器）"
      : isLinuxTarget
        ? "Linux 隐私屏将在后续版本支持"
        : "串流时自动熄灭被控端物理显示器，断开自动恢复（需开启虚拟显示器）";
  }

  const edSub = document.getElementById("remoteEditorSubtitle");
  if (edSub) {
    edSub.textContent = resolveRemoteEditorSubtitle(editingRemoteSection, {
      isHeadless,
      isAndroidTarget,
      isMacTarget,
      isLinuxTarget,
      isStream,
      isStreamOnlyTarget,
    });
  }
  const intSub = document.getElementById("reInterceptKeysSub");
  if (intSub) {
    intSub.textContent = isMacTarget
      ? "远控窗口位于前台并获得焦点时接管 Cmd / Option+Tab 等组合键，切出焦点或按 Ctrl+Alt 临时关闭"
      : isLinuxTarget
        ? "远控窗口获得焦点时接管 Super / Alt+Tab 等组合键，切出焦点或按 Ctrl+Alt 临时关闭"
        : isAndroidTarget
          ? "远控窗口获得焦点时将按键与导航键发送给 Android 被控端"
          : "远控窗口位于前台并获得焦点时接管 Win / Alt+Tab / Alt+F4 等组合键，切出焦点或按 Ctrl+Alt 临时关闭";
  }
  const clipSub = document.getElementById("reClipSub");
  if (clipSub) {
    clipSub.textContent = isAndroidTarget
      ? "允许本机与被控端 Android 双向同步剪贴板"
      : isMacTarget
        ? "允许本机与被控端 Mac 双向同步剪贴板"
        : isLinuxTarget
          ? "允许本机与被控端 Linux 双向同步剪贴板"
          : "允许本机与被控端 Windows 双向同步剪贴板";
  }

  document.querySelectorAll("#reProtocolChips .chip").forEach((c) => {
    const hidden = isStreamOnlyTarget && c.dataset.val === "RDP";
    c.classList.toggle("hidden", hidden);
    c.disabled = hidden;
    c.classList.toggle("is-disabled", false);
    c.title = "";
    c.classList.toggle("selected", c.dataset.val === editorState.sessionProtocol);
  });
  document.querySelectorAll("#reTransportChips .chip").forEach((c) => {
    if (c.dataset.val === "DIRECT_TCP") {
      c.classList.toggle("hidden", isStream);
    }
    c.classList.toggle("selected", c.dataset.val === editorState.transportMode);
  });
  const isDirectTcp = !isStream && editorState.transportMode === "DIRECT_TCP";
  document.getElementById("reAutoSwitchRow").classList.toggle("hidden", editorState.transportMode !== "P2P_FIRST");
  const showP2PRow = editorState.transportMode === "P2P_FIRST" || editingRemoteSection === "P2P";
  document.getElementById("reAggressivePunchRow").classList.toggle("hidden", !showP2PRow);
  const curPrewarm = editorState.idlePrewarmMode || "lan";
  const curStrength = editorState.punchStrength || "auto";
  document.querySelectorAll("#reIdlePrewarmChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.val === curPrewarm);
  });
  document.querySelectorAll("#reIdlePrewarmHints .option-hint-item").forEach((el) => {
    el.classList.toggle("active", el.dataset.val === curPrewarm);
  });
  document.querySelectorAll("#rePunchStrengthChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.val === curStrength);
  });
  document.querySelectorAll("#rePunchStrengthHints .option-hint-item").forEach((el) => {
    el.classList.toggle("active", el.dataset.val === curStrength);
  });
  document.getElementById("reTunnelSection").classList.toggle("hidden", isDirectTcp);
  document.getElementById("reRelaySection")?.classList.toggle("hidden", isDirectTcp);
  document.getElementById("reDirectTcpSection").classList.toggle("hidden", isHeadless || !isDirectTcp);
  document.getElementById("rePortLabel").textContent = "RDP 端口 (默认 3389)";

  document.getElementById("reDisplayDivider")?.classList.toggle("hidden", isHeadless && isNewProfile);
  const displaySectionTitleEl = document.getElementById("reDisplaySectionTitle");
  if (displaySectionTitleEl) {
    displaySectionTitleEl.classList.toggle("hidden", isHeadless && isNewProfile);
    displaySectionTitleEl.textContent = isHeadless
      ? "安全设置"
      : isStream
        ? "画质与显示（串流）"
        : "画质与显示（RDP）";
  }
  document.getElementById("reScaleLabel").textContent = isStream
    ? "显示缩放"
    : "显示缩放";
  document.getElementById("reStreamQualitySection").classList.toggle("hidden", isHeadless || !isStream);
  document.getElementById("reStreamBehaviorSection").classList.toggle("hidden", isHeadless || !isStream);
  document.getElementById("reDynResRow").classList.toggle("hidden", isHeadless || isStream || isAndroidTarget);
  document.getElementById("reAudioSub").textContent = isStream
    ? (!isStreamOnlyTarget
        ? "将被控端声音转发至本机。麦克风请在远控时通过「声音设置」开启"
        : "将被控端声音转发至本机播放")
    : "对应 Windows RDP 音频模式 audiomode:0";

  const vddOn = document.getElementById("reVirtualDisplayCheck").checked;
  const privChk = document.getElementById("rePrivacyScreenCheck");
  privChk.disabled = !vddOn;
  if (!vddOn) privChk.checked = false;
  const linuxScaleField = document.getElementById("reLinuxScaleModeField");
  if (linuxScaleField) {
    linuxScaleField.classList.toggle("hidden", isHeadless || !isLinuxTarget || !isStream || !vddOn);
  }
  const normLinuxScaleMode = normalizeLinuxScaleModeJS(editorState.linuxScaleMode);
  editorState.linuxScaleMode = normLinuxScaleMode;
  document.querySelectorAll("#reLinuxScaleModeChips .chip").forEach((c) => {
    c.classList.toggle("selected", c.dataset.val === normLinuxScaleMode);
  });
  const linuxScaleHint = document.getElementById("reLinuxScaleModeHint");
  if (linuxScaleHint) {
    linuxScaleHint.textContent = normLinuxScaleMode === "fractional"
      ? "保持完整目标分辨率并启用桌面高分屏缩放：适合 200% 原生高分或需要完整物理像素（非整数倍 GPU 占用较高）"
      : "等比降低虚拟屏渲染分辨率并放大显示：兼容所有应用、GPU 占用更低、文字不模糊";
  }

  const hasPinnedFP = Boolean(document.getElementById("rePeerFpInput").value.trim());
  document.getElementById("reTunnelSummaryTitle").textContent = hasPinnedFP
    ? "已自动绑定配对凭据与 mTLS 证书"
    : "隧道连接凭据";
  document.getElementById("reTunnelAdvancedFields").classList.toggle("hidden", !editorState.tunnelAdvOpen);
  document.getElementById("reTunnelToggleAdvBtn").textContent = editorState.tunnelAdvOpen ? "收起高级凭据" : "展开高级凭据";

  document.querySelectorAll("#reDisplayModeChips .chip").forEach((c) => {
    c.classList.toggle("selected", (c.dataset.val === "true") === editorState.fullscreen);
  });
  const resChipsEl = document.getElementById("reResolutionChips");
  if (resChipsEl) {
    if (!desktopResolutionChipsTemplateHtml) {
      desktopResolutionChipsTemplateHtml = resChipsEl.innerHTML;
    }
    if (isAndroidTarget) {
      const opts = buildAndroidResolutionOptionsJS(editorState.hostScreenWidth, editorState.hostScreenHeight);
      const effMode = resolveEffectiveAndroidOptionModeJS(
        editorState.androidResolutionMode,
        editorState.hostScreenWidth,
        editorState.hostScreenHeight
      );
      resChipsEl.innerHTML = "";
      for (const opt of opts) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = `chip${effMode === opt.mode ? " selected" : ""}`;
        btn.dataset.androidMode = opt.mode;
        btn.dataset.w = String(opt.w);
        btn.dataset.h = String(opt.h);
        btn.textContent = opt.label;
        btn.onclick = () => {
          editorState.androidResolutionMode = opt.mode;
          editorState.width = opt.w;
          editorState.height = opt.h;
          syncRemoteEditorUI();
        };
        resChipsEl.appendChild(btn);
      }
    } else {
      if (resChipsEl.dataset.renderedFor !== "desktop") {
        resChipsEl.innerHTML = desktopResolutionChipsTemplateHtml;
      }
      const autoResLabel = editorState.fullscreen ? "跟随本机显示器" : "跟随窗口";
      document.querySelectorAll("#reResolutionChips .chip").forEach((c) => {
        const cw = Number(c.dataset.w) || 0;
        const ch = Number(c.dataset.h) || 0;
        if (cw === 0 && ch === 0) {
          c.textContent = autoResLabel;
        }
        c.classList.toggle("selected", cw === editorState.width && ch === editorState.height);
        c.onclick = () => {
          editorState.width = Number(c.dataset.w) || 0;
          editorState.height = Number(c.dataset.h) || 0;
          syncRemoteEditorUI();
        };
      });
    }
    resChipsEl.dataset.renderedFor = isAndroidTarget ? "android" : "desktop";
  }
  document.querySelectorAll("#reScaleChips .chip").forEach((c) => {
    const val = Number(c.dataset.val) || 0;
    c.classList.toggle("selected", val === editorState.scalePercent);
  });
  document.querySelectorAll("#reStreamFpsChips .chip").forEach((c) => {
    c.classList.toggle("selected", Number(c.dataset.val) === editorState.streamFps);
  });
  syncStreamBitrateControls(editorState.targetBitrateMbps);
  document.querySelectorAll("#reStreamCodecChips .chip").forEach((c) => {
    c.classList.toggle("selected", (c.dataset.val === "true") === editorState.preferHevc);
  });
  renderRemoteEncoderChips();

  applyRemoteEditorSectionScope(editingRemoteSection, isStream, isHeadless);
}

function wireDeviceTileScroll(row) {
  if (!row || !globalThis.LdqDeviceTiles) return;
  globalThis.LdqDeviceTiles.wireDeviceTileScroll(row, {
    canReorder: () => !ddFileConnecting,
  });
}

function wireRemoteClientEvents() {
  document.getElementById("disconnectAllRemoteBtn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const next = await appApi().DisconnectRemoteClient();
      currentClientSnap = next;
      renderRemoteClientUI(next);
      showToast("已断开全部远程桌面连接");
    } catch (err) {
      showToast(`断开失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("localTerminalHeaderBtn")?.addEventListener("click", () => {
    void openLocalTerminalWindow("");
  });

  document.getElementById("refreshRemoteStatusBtn")?.addEventListener("click", () => {
    void refreshSnapshot(true);
    void probeRemoteHosts(true);
  });

  document.getElementById("openPairRemoteBtn").onclick = () => openPairRemoteModal("add-peer");
  document.getElementById("legacyClientsHead")?.addEventListener("click", () => {
    legacyClientsExpanded = !legacyClientsExpanded;
    const profiles = currentClientSnap?.profiles || [];
    const clients = currentSnapshot?.authorizedClients || [];
    const { legacyClients } = computeUnifiedClientMatches(profiles, clients);
    applyLegacyClientsCollapseUI(legacyClients.length > 0);
  });
  document.getElementById("localControlledCardHead")?.addEventListener("click", (ev) => {
    if (ev.target && ev.target.closest("#kickAllLocalControllersBtn")) return;
    toggleLocalControlledCollapsed();
  });
  document.getElementById("localTerminalsCardHead")?.addEventListener("click", (ev) => {
    if (ev.target && ev.target.closest("#installWtProfileBtn, #killAllLocalTerminalsBtn")) return;
    toggleLocalTerminalsCollapsed();
  });
  document.getElementById("activeRemoteCardHead")?.addEventListener("click", (ev) => {
    if (ev.target && ev.target.closest("#disconnectAllRemoteBtn")) return;
    toggleActiveRemoteCollapsed();
  });
  document.getElementById("activePortForwardCardHead")?.addEventListener("click", (ev) => {
    if (ev.target && ev.target.closest("#stopAllPortForwardBtn")) return;
    toggleActivePortForwardCollapsed();
  });
  document.getElementById("activeDiskMountCardHead")?.addEventListener("click", (ev) => {
    if (ev.target && ev.target.closest("#stopAllDiskMountBtn")) return;
    toggleActiveDiskMountCollapsed();
  });
  applyLocalControlledCollapseUI();
  applyLocalTerminalsCollapseUI();
  applyActiveRemoteCollapseUI();
  applyActivePortForwardCollapseUI();
  applyActiveDiskMountCollapseUI();

  // Pairing modal handlers
  document.querySelectorAll("#addDeviceTabChips .chip").forEach((c) => {
    c.onclick = () => {
      if (!pairRemoteInFlight) setAddDeviceTab(c.dataset.addtab);
    };
  });
  document.querySelectorAll("#pairModeChips .chip").forEach((c) => {
    c.onclick = () => {
      if (!pairRemoteInFlight) setPairRemoteMode(c.dataset.mode);
    };
  });
  document.getElementById("pairPinInput").addEventListener("input", (e) => {
    e.currentTarget.value = e.currentTarget.value
      .toUpperCase()
      .replace(/[^0-9A-Z-\s]/g, "")
      .slice(0, 16);
  });
  document.getElementById("pairToggleServerBtn").onclick = () => {
    const row = document.getElementById("pairServerRow");
    const open = row.classList.contains("hidden");
    row.classList.toggle("hidden", !open);
    document.getElementById("pairToggleServerBtn").textContent = open ? "收起临时地址" : "临时补充其他中转地址";
  };
  document.getElementById("pairServerInput").addEventListener("input", updatePairServerSummaryHint);
  document.getElementById("pairGoSettingsBtn").onclick = () => {
    closePairRemoteModal();
    switchTab("advanced");
    if (currentRelayPool.length === 0) {
      relayPoolEditor.addDraftRow();
    }
  };
  document.getElementById("reGoSettingsBtn").onclick = () => {
    closeRemoteEditorModal();
    switchTab("advanced");
    if (currentRelayPool.length === 0) {
      relayPoolEditor.addDraftRow();
    }
  };
  document.getElementById("pairRemoteCloseBtn").onclick = closePairRemoteModal;
  document.getElementById("pairRemoteCancelBtn").onclick = closePairRemoteModal;
  document.getElementById("pairRemoteOpenManualBtn").onclick = () => {
    closePairRemoteModal();
    openRemoteEditorModal(null);
  };
  document.getElementById("pairRemoteSubmitBtn").onclick = async () => {
    if (pairRemoteInFlight) return;
    const statusBanner = document.getElementById("pairRemoteStatusBanner");
    const errBanner = document.getElementById("pairRemoteErrorBanner");
    const submitBtn = document.getElementById("pairRemoteSubmitBtn");
    errBanner.classList.add("hidden");

    const devName = document.getElementById("pairDeviceNameInput").value.trim();
    const req = {
      deviceName: devName,
      pinCode: "",
      qrUri: "",
      serverAddr: "",
      serverPort: Number(document.getElementById("pairPortInput").value) || 34880,
      relayPoolIds: [],
      allowPeerControlMe: Boolean(document.getElementById("pairAllowControlMeToggle")?.checked),
      timeoutMs: 20000,
    };
    if (pairRemoteMode === "qr") {
      req.qrUri = document.getElementById("pairQrInput").value.trim();
      if (!req.qrUri) {
        errBanner.textContent = "请先粘贴被控设备的 ldq://pair?... 二维码内容";
        errBanner.classList.remove("hidden");
        return;
      }
    } else {
      req.pinCode = document.getElementById("pairPinInput").value.replace(/[^0-9A-Za-z]/g, "").toUpperCase();
      if (req.pinCode.length < 8 || req.pinCode.length > 12) {
        errBanner.textContent = "请输入完整的配对码";
        errBanner.classList.remove("hidden");
        return;
      }
      req.relayPoolIds = getRelayPoolViewApi().expandPoolIdsWithFreeGroup(selectedPairRelayIds, currentRelayPool);
      req.serverAddr = document.getElementById("pairServerInput").value.trim();
      req.peerHintIp = document.getElementById("pairPeerHintInput")?.value.trim() || "";
    }

    pairRemoteInFlight = true;
    submitBtn.disabled = true;
    submitBtn.textContent = "配对中...";
    statusBanner.classList.remove("hidden");
    try {
      const res = await appApi().PairRemoteHost(req);
      currentClientSnap = res.snapshot;
      renderRemoteClientUI(res.snapshot);
      pairRemoteInFlight = false;
      closePairRemoteModal();
      void refreshSnapshot(false);
      void probeRemoteHosts(true);
      showToast(`✅ 已配对「${res.profile.name}」并完成证书锁定`);
      if (isProfileHeadless(res.profile, null)) {
        openDeviceDetailCardModal(res.profile);
      } else if (!res.profile.username) {
        openRemoteEditorModal(res.profile);
      }
    } catch (err) {
      errBanner.textContent = String(err?.message || err);
      errBanner.classList.remove("hidden");
    } finally {
      pairRemoteInFlight = false;
      submitBtn.disabled = false;
      submitBtn.textContent = "开始配对";
      statusBanner.classList.add("hidden");
    }
  };

  // Remote host editor handlers
  document.getElementById("reUsernameInput").addEventListener("input", syncRemoteEditorUI);
  document.getElementById("rePasswordInput").addEventListener("input", syncRemoteEditorUI);
  document.getElementById("reUnlockPasswordInput").addEventListener("input", syncRemoteEditorUI);
  document.getElementById("reTogglePassBtn").onclick = (e) => {
    const inp = document.getElementById("rePasswordInput");
    const show = inp.type === "password";
    inp.type = show ? "text" : "password";
    e.currentTarget.textContent = show ? "隐藏" : "显示";
  };
  document.getElementById("reToggleUnlockPassBtn").onclick = (e) => {
    const inp = document.getElementById("reUnlockPasswordInput");
    const show = inp.type === "password";
    inp.type = show ? "text" : "password";
    e.currentTarget.textContent = show ? "隐藏" : "显示";
  };
  document.querySelectorAll("#reProtocolChips .chip").forEach((c) => {
    c.onclick = () => {
      const localControllerOS = String(currentSnapshot?.hostOs || "").toLowerCase();
      if ((localControllerOS === "darwin" || localControllerOS === "linux") && c.dataset.val === "RDP") {
        showToast("当前平台控制端仅支持串流模式 (DirectStream)");
        return;
      }
      if ((editorState.hostOS === "darwin" || editorState.hostOS === "linux" || editorState.hostOS === "android") && c.dataset.val === "RDP") {
        showToast("当前被控端仅支持串流模式 (DirectStream)");
        return;
      }
      const prevIsStream = editorState.sessionProtocol === "DIRECT_STREAM";
      const curPort = Number(document.getElementById("rePortInput").value);
      if (curPort > 0 && !prevIsStream) {
        editorState.rdpPort = curPort;
      }
      editorState.sessionProtocol = c.dataset.val === "DIRECT_STREAM" ? "DIRECT_STREAM" : "RDP";
      if (editorState.sessionProtocol === "DIRECT_STREAM" && editorState.transportMode === "DIRECT_TCP") {
        editorState.transportMode = "P2P_FIRST";
      }
      document.getElementById("rePortInput").value = String(editorState.rdpPort || 3389);
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reTransportChips .chip").forEach((c) => {
    c.onclick = () => {
      if (editorState.sessionProtocol === "DIRECT_STREAM" && c.dataset.val === "DIRECT_TCP") {
        return;
      }
      editorState.transportMode = c.dataset.val;
      if (c.dataset.val === "DIRECT_TCP") {
        const curHost = document.getElementById("reHostInput").value.trim();
        const byId = new Map(currentRelayPool.map((e) => [e.id, e]));
        const curSrv = selectedReRelayIds.map((id) => byId.get(id)?.addr || "").filter(Boolean).join(",");
        if (isHostMirroringTunnelServer(curHost, curSrv, 34880)) {
          document.getElementById("reHostInput").value = "";
        }
      }
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reIdlePrewarmChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.idlePrewarmMode = c.dataset.val || "lan";
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#rePunchStrengthChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.punchStrength = c.dataset.val || "auto";
      syncRemoteEditorUI();
    };
  });
  document.getElementById("reTunnelToggleAdvBtn").onclick = () => {
    editorState.tunnelAdvOpen = !editorState.tunnelAdvOpen;
    syncRemoteEditorUI();
  };
  document.getElementById("reClearFpBtn").onclick = () => {
    document.getElementById("rePeerFpInput").value = "";
    syncRemoteEditorUI();
  };
  document.querySelectorAll("#reDisplayModeChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.fullscreen = c.dataset.val === "true";
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reResolutionChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.width = Number(c.dataset.w) || 0;
      editorState.height = Number(c.dataset.h) || 0;
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reScaleChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.scalePercent = Number(c.dataset.val) || 0;
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reLinuxScaleModeChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.linuxScaleMode = normalizeLinuxScaleModeJS(c.dataset.val);
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reStreamFpsChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.streamFps = Number(c.dataset.val) || 60;
      syncRemoteEditorUI();
    };
  });
  document.querySelectorAll("#reStreamBitrateChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.targetBitrateMbps = Number(c.dataset.val) || 0;
      syncRemoteEditorUI();
    };
  });
  document.getElementById("reStreamBitrateSlider")?.addEventListener("input", (e) => {
    editorState.targetBitrateMbps = sliderStepToBitrateMbps(e.target.value);
    syncStreamBitrateControls(editorState.targetBitrateMbps);
  });
  document.querySelectorAll("#reStreamCodecChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.preferHevc = c.dataset.val === "true";
      syncRemoteEditorUI();
    };
  });
  document.getElementById("reAudioCheck")?.addEventListener("change", syncRemoteEditorUI);
  document.getElementById("reAudioVolumeSlider")?.addEventListener("input", (e) => {
    editorState.audioVolume = clampAudioVolumeJS(e.target.value);
    const lbl = document.getElementById("reAudioVolumeValue");
    if (lbl) lbl.textContent = `${editorState.audioVolume}%`;
  });
  document.querySelectorAll("#reMicCodecChips .chip").forEach((c) => {
    c.onclick = () => {
      editorState.microphoneCodec = normalizeMicCodecJS(c.dataset.val);
      syncRemoteEditorUI();
    };
  });
  document.getElementById("reVirtualDisplayCheck").addEventListener("change", syncRemoteEditorUI);
  document.getElementById("reAutoUnlockCheck").addEventListener("change", syncRemoteEditorUI);
  document.getElementById("reRequireAuthCheck")?.addEventListener("change", async (ev) => {
    const chk = ev.target;
    const targetEnabled = Boolean(chk.checked);
    const id = editingRemoteProfileId || "";
    if (!id || !appApi().SetProfileRequireAuthBeforeConnect) {
      chk.checked = !targetEnabled;
      return;
    }
    chk.disabled = true;
    try {
      const next = await appApi().SetProfileRequireAuthBeforeConnect(id, targetEnabled);
      if (next) {
        currentClientSnap = next;
        renderRemoteClientUI(next);
        const updatedProf = findRemoteProfileById(id);
        chk.checked = Boolean(updatedProf?.requireAuthBeforeConnect);
      }
      showToast(targetEnabled ? "已开启连接前验证" : "已关闭连接前验证");
    } catch (err) {
      chk.checked = !targetEnabled;
      if (!isAuthCanceledError(err)) {
        showToast(err?.message || String(err), true);
      }
    } finally {
      chk.disabled = false;
    }
  });

  document.getElementById("reControlledToggle")?.addEventListener("click", () => {
    reControlledExpanded = !reControlledExpanded;
    if (editingRemoteProfileId) {
      renderControlledStatusPanel(editingRemoteProfileId, "re");
    }
  });
  document.getElementById("ddControlledToggle")?.addEventListener("click", () => {
    ddControlledExpanded = !ddControlledExpanded;
    if (detailCardProfileId) {
      renderControlledStatusPanel(detailCardProfileId, "dd");
    }
  });

  bindModalBackdropDismiss("deviceDetailModal", closeDeviceDetailCardModal);
  document.getElementById("ddCloseBtn")?.addEventListener("click", closeDeviceDetailCardModal);
  const triggerHeroConnect = () => {
    if (ddFileConnecting) return;
    const p = findRemoteProfileById(detailCardProfileId);
    if (!p || isProfileConnecting(p.id)) return;
    const activeSess = findActiveSessionByProfileId(p.id);
    const isActiveHost = Boolean(activeSess);
    const st = currentClientSnap?.hostStatuses?.[p.id];
    if (isProfileControlDenied(p, st, isActiveHost)) {
      showToast("对方未允许你控制此设备", true);
      return;
    }
    const isOnline = isActiveHost || Boolean(st?.online);
    if (isProfileHeadless(p, st)) {
      if (!isOnline && !isTerminalWindowOpenForProfile(p.id)) return;
      void openDeviceTerminalFromCard();
      return;
    }
    if (!isActiveHost && !isOnline) return;
    void launchOrFocusRemoteProfile(p, {
      preferReopenIfRunning: true,
      onBusyChange: (busy) => {
        if (busy) {
          ddConnectingProfileIds.add(p.id);
        } else {
          ddConnectingProfileIds.delete(p.id);
        }
        renderDeviceDetailCard();
      },
      onSuccess: () => {
        closeDeviceDetailCardModal();
      },
    });
  };
  document.getElementById("ddHeroTrigger")?.addEventListener("click", triggerHeroConnect);
  document.getElementById("ddHeroTrigger")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" || ev.key === " ") {
      ev.preventDefault();
      triggerHeroConnect();
    }
  });

  wireDeviceTileScroll(document.getElementById("ddTilesRow"));
  document.querySelectorAll("#ddTilesRow .dd-tile").forEach((tileBtn) => {
    tileBtn.addEventListener("click", () => {
      if (ddFileConnecting) return;
      const tile = tileBtn.dataset.tile || "";
      if (tile === "TERMINAL") {
        void openDeviceTerminalFromCard();
        return;
      }
      if (tile === "FILE_TRANSFER") {
        void openDeviceFileTransferFromCard();
        return;
      }
      const p = findRemoteProfileById(detailCardProfileId);
      if (tile === "PORT_FORWARD") {
        if (p) openPortForwardModal(p);
        return;
      }
      if (tile === "DISK_MOUNT") {
        if (p) openDiskMountModal(p);
        return;
      }
      if (p) {
        openRemoteEditorModal(p, tile);
      }
    });
  });

  document.getElementById("stopAllPortForwardBtn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const next = await appApi().StopAllStandalonePortForwards();
      currentClientSnap = next;
      renderRemoteClientUI(next);
      showToast("已断开全部独立端口映射");
    } catch (err) {
      showToast(`全部断开失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("stopAllDiskMountBtn")?.addEventListener("click", async (e) => {
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const next = await appApi().StopAllDesktopMounts();
      currentClientSnap = next;
      renderRemoteClientUI(next);
      showToast("已卸载全部远程磁盘挂载");
    } catch (err) {
      showToast(`全部卸载失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById("pfModalCloseBtn")?.addEventListener("click", closePortForwardModal);
  bindModalBackdropDismiss("portForwardModal", closePortForwardModal);
  document.getElementById("pfStandaloneToggle")?.addEventListener("change", async (ev) => {
    if (!pfModalProfileId || pfStandalonePending) return;
    const enable = Boolean(ev.target.checked);
    pfStandalonePending = true;
    renderPortForwardModal(true);
    try {
      const next = enable
        ? await appApi().StartStandalonePortForward(pfModalProfileId)
        : await appApi().StopStandalonePortForward(pfModalProfileId);
      currentClientSnap = next;
      renderRemoteClientUI(next);
      showToast(enable ? "已开启独立端口映射" : "已关闭独立端口映射");
    } catch (err) {
      if (!isAuthCanceledError(err)) {
        showToast(`${enable ? "开启" : "关闭"}独立端口映射失败：${err?.message || err}`, true);
      }
    } finally {
      pfStandalonePending = false;
      if (pfModalProfileId) renderPortForwardModal(true);
    }
  });
  document.getElementById("pfAddRuleBtn")?.addEventListener("click", () => {
    openPortForwardRuleEditor(null);
  });
  document.querySelectorAll("#pfEditorDirSeg .pf-seg-btn").forEach((btn) => {
    btn.addEventListener("click", () => {
      setPortForwardEditorDirection(btn.dataset.dir || "forward");
    });
  });
  document.getElementById("pfEdCancelBtn")?.addEventListener("click", closePortForwardRuleEditor);
  document.getElementById("pfEdSaveBtn")?.addEventListener("click", async () => {
    const p = findRemoteProfileById(pfModalProfileId);
    if (!p) return;
    const localPort = Number((document.getElementById("pfEdLocalPort")?.value || "").replace(/\D/g, ""));
    const remotePort = Number((document.getElementById("pfEdRemotePort")?.value || "").replace(/\D/g, ""));
    const targetHost = (document.getElementById("pfEdTargetHost")?.value || "").trim() || "127.0.0.1";
    const name = (document.getElementById("pfEdName")?.value || "").trim();
    const candidate = normalizePortForwardRuleJS({
      id: pfEditingRuleId,
      name,
      direction: pfEditorDirection,
      enabled: true,
      localPort,
      remotePort,
      remoteHost: pfEditorDirection === "forward" ? targetHost : "127.0.0.1",
      localHost: pfEditorDirection === "reverse" ? targetHost : "127.0.0.1",
    });
    const existing = Array.isArray(p.portForwards) ? p.portForwards : [];
    const nextRules = pfEditingNewRule
      ? [...existing, candidate]
      : existing.map((r) => (r.id === candidate.id ? { ...candidate, enabled: r.enabled } : r));
    const valErr = validatePortForwardRulesJS(nextRules);
    const errBanner = document.getElementById("pfEdValidationBanner");
    if (valErr) {
      if (errBanner) {
        errBanner.textContent = valErr;
        errBanner.classList.remove("hidden");
      }
      return;
    }
    const ok = await savePortForwardRulesFromModal(nextRules);
    if (ok) {
      closePortForwardRuleEditor();
    }
  });

  document.getElementById("dmModalCloseBtn")?.addEventListener("click", closeDiskMountModal);
  bindModalBackdropDismiss("diskMountModal", closeDiskMountModal);
  document.getElementById("dmWinFspGuideBtn")?.addEventListener("click", openWinFspGuideModal);
  document.getElementById("dmWinFspRecheckBtn")?.addEventListener("click", () => {
    void refreshWinFspStatus(true);
  });
  document.getElementById("winfspGuideCloseBtn")?.addEventListener("click", closeWinFspGuideModal);
  document.getElementById("winfspGuideDoneBtn")?.addEventListener("click", closeWinFspGuideModal);
  bindModalBackdropDismiss("winfspGuideModal", closeWinFspGuideModal);
  document.getElementById("winfspGuideRecheckBtn")?.addEventListener("click", () => {
    void refreshWinFspStatus(true);
  });
  document.getElementById("winfspCopyCmdBtn")?.addEventListener("click", () => {
    void copyPlainText("winget install WinFsp.WinFsp", "已复制 winget 安装命令");
  });
  document.getElementById("winfspOpenSiteBtn")?.addEventListener("click", () => {
    const url = "https://winfsp.dev/rel/";
    if (window.runtime?.BrowserOpenURL) {
      window.runtime.BrowserOpenURL(url);
    } else {
      window.open(url, "_blank", "noopener,noreferrer");
    }
  });
  document.getElementById("dmMasterToggle")?.addEventListener("change", async (ev) => {
    if (!dmModalProfileId || dmTogglePending) return;
    const enable = Boolean(ev.target.checked);
    dmTogglePending = true;
    renderDiskMountModal(true);
    try {
      const next = enable
        ? await appApi().StartDesktopMountsForProfile(dmModalProfileId)
        : await appApi().StopDesktopMountsForProfile(dmModalProfileId);
      currentClientSnap = next;
      renderRemoteClientUI(next);
      showToast(enable ? "已开启磁盘挂载" : "已卸载全部挂载");
    } catch (err) {
      if (!isAuthCanceledError(err)) {
        showToast(`${enable ? "挂载" : "卸载"}失败：${err?.message || err}`, true);
      }
    } finally {
      dmTogglePending = false;
      if (dmModalProfileId) renderDiskMountModal(true);
    }
  });
  document.getElementById("dmAddRuleBtn")?.addEventListener("click", () => {
    openDiskMountRuleEditor(null);
  });
  document.getElementById("dmEdCancelBtn")?.addEventListener("click", closeDiskMountRuleEditor);
  document.getElementById("dmEdSaveBtn")?.addEventListener("click", async () => {
    const p = findRemoteProfileById(dmModalProfileId);
    if (!p) return;
    const localOs = getLocalOSClient();
    const rawMP = (document.getElementById("dmEdMountPoint")?.value || "").trim();
    const errBanner = document.getElementById("dmEdValidationBanner");
    if (localOs === "windows" && rawMP) {
      const cleaned = rawMP.replace(/[\\/]+$/, "");
      if (!/^[a-zA-Z]:?$/.test(cleaned)) {
        if (errBanner) {
          errBanner.textContent = "Windows 本地盘符格式如 Z:（或留空自动选择）";
          errBanner.classList.remove("hidden");
        }
        return;
      }
    }
    const candidate = {
      id: dmEditingRuleId || "",
      name: (document.getElementById("dmEdName")?.value || "").trim(),
      mountPoint: rawMP,
      remotePath: (document.getElementById("dmEdRemotePath")?.value || "").trim(),
      readOnly: Boolean(document.getElementById("dmEdReadOnly")?.checked),
      allowOther: localOs === "linux" ? Boolean(document.getElementById("dmEdAllowOther")?.checked) : false,
      autoStart: Boolean(document.getElementById("dmEdAutoStart")?.checked),
      enabled: true,
    };
    const existing = findStandaloneMountsByProfile(p.id).map(formatMountRuleFromStatus);
    const nextRules = dmEditingNewRule
      ? [...existing, candidate]
      : existing.map((r) => (r.id === candidate.id ? { ...candidate, enabled: r.enabled } : r));
    const ok = await saveMountRulesFromModal(nextRules);
    if (ok) {
      closeDiskMountRuleEditor();
    }
  });

  document.getElementById("ddDeleteBtn")?.addEventListener("click", async (e) => {
    const p = findRemoteProfileById(detailCardProfileId);
    if (!p || ddFileConnecting || isProfileConnecting(p.id)) return;
    const btn = e.currentTarget;
    if (!ddDeleteArmed) {
      ddDeleteArmed = true;
      btn.classList.add("is-armed");
      btn.textContent = "确认删除";
      if (ddDeleteArmTimer) clearTimeout(ddDeleteArmTimer);
      ddDeleteArmTimer = setTimeout(() => {
        resetDeviceDetailDeleteArm();
      }, 3600);
      return;
    }
    resetDeviceDetailDeleteArm();
    btn.disabled = true;
    try {
      const targetName = p.name || p.tunnelRoom || "远端主机";
      const next = await appApi().DeleteRemoteProfile(p.id);
      currentClientSnap = next;
      closeDeviceDetailCardModal();
      renderRemoteClientUI(next);
      void refreshSnapshot(false);
      showToast(`已删除设备：${targetName}`);
    } catch (err) {
      showToast(`删除失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  });
  document.getElementById("takeoverCancelBtn")?.addEventListener("click", closeTakeoverConfirmModal);
  document.getElementById("takeoverProceedBtn")?.addEventListener("click", () => {
    const fn = pendingTakeoverConfirmFn;
    closeTakeoverConfirmModal();
    if (fn) void fn();
  });

  document.getElementById("remoteEditorCloseBtn").onclick = closeRemoteEditorModal;
  document.getElementById("remoteEditorCancelBtn").onclick = closeRemoteEditorModal;
  document.getElementById("remoteEditorDeleteBtn").onclick = async (e) => {
    if (!editingRemoteProfileId) return;
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const targetName = document.getElementById("reNameInput").value.trim() || "远端主机";
      const next = await appApi().DeleteRemoteProfile(editingRemoteProfileId);
      currentClientSnap = next;
      renderRemoteClientUI(next);
      closeRemoteEditorModal();
      void refreshSnapshot(false);
      showToast(`已删除设备：${targetName}`);
    } catch (err) {
      showToast(`删除失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  };
  document.getElementById("remoteEditorSaveBtn").onclick = async (e) => {
    const btn = e.currentTarget;
    const isStream = editorState.sessionProtocol === "DIRECT_STREAM";
    const effectiveTransport = (isStream && editorState.transportMode === "DIRECT_TCP")
      ? "P2P_FIRST"
      : editorState.transportMode;
    const byId = new Map(currentRelayPool.map((e) => [e.id, e]));
    const expandedReIds = getRelayPoolViewApi().expandPoolIdsWithFreeGroup(selectedReRelayIds, currentRelayPool);
    const selectedPoolEntries = expandedReIds.map((id) => byId.get(id)).filter(Boolean);
    if (effectiveTransport !== "DIRECT_TCP" && selectedPoolEntries.length === 0) {
      showToast("请至少选择一个中转节点（可在「设置」中添加）", true);
      return;
    }
    const relayEntries = selectedPoolEntries.map((e) => ({
      name: e.name || "",
      addr: e.addr,
      token: e.token || "",
      tokenConfigured: Boolean(e.tokenConfigured && !String(e.token || "").trim()),
      presetKey: e.presetKey || "",
      p2pOnly: Boolean(e.p2pOnly),
    }));
    const tunnelSrvVal = relayEntries.map((e) => e.addr).join(",");
    const tunnelPortVal = 34880;
    const uniformRelayTok = relayEntries.length > 0 && relayEntries.every((e) => e.token === relayEntries[0].token)
      ? relayEntries[0].token
      : "";
    let hostVal = document.getElementById("reHostInput").value.trim();
    if (effectiveTransport === "DIRECT_TCP") {
      if (!hostVal) {
        showToast("RDP 直连模式请填写被控设备的 IP 或域名", true);
        document.getElementById("reHostInput").focus();
        return;
      }
    } else if (isHostMirroringTunnelServer(hostVal, tunnelSrvVal, tunnelPortVal)) {
      hostVal = "";
    }

    btn.disabled = true;
    const typedPort = Number(document.getElementById("rePortInput").value);
    if (typedPort > 0 && !isStream) {
      editorState.rdpPort = typedPort;
    }
    const payload = {
      id: editingRemoteProfileId,
      name: document.getElementById("reNameInput").value.trim(),
      host: hostVal,
      port: editorState.rdpPort || 3389,
      streamPort: editorState.streamPort || 34890,
      username: document.getElementById("reUsernameInput").value.trim(),
      password: document.getElementById("rePasswordInput").value,
      unlockPassword: document.getElementById("reUnlockPasswordInput").value,
      domain: document.getElementById("reDomainInput").value.trim(),
      sessionProtocol: editorState.sessionProtocol,
      hostOs: editorState.hostOS || "",
      hostHeadless: Boolean(editorState.isHeadless),
      transportMode: effectiveTransport,
      autoSwitchRelay: document.getElementById("reAutoSwitchCheck").checked,
      idlePrewarmMode: editorState.idlePrewarmMode || "lan",
      punchStrength: editorState.punchStrength || "auto",
      aggressivePunch: (editorState.punchStrength || "auto") !== "gentle",
      tunnelServer: tunnelSrvVal,
      relayServers: relayEntries,
      relayPoolIds: expandedReIds,
      tunnelPort: tunnelPortVal,
      tunnelRoom: document.getElementById("reTunnelRoomInput").value.trim() || "win-pc",
      tunnelToken: document.getElementById("reTunnelTokenInput").value,
      tunnelServerToken: uniformRelayTok,
      peerCertFingerprint: document.getElementById("rePeerFpInput").value.trim(),
      hostScreenWidth: editorState.hostScreenWidth || 0,
      hostScreenHeight: editorState.hostScreenHeight || 0,
      androidResolutionMode: editorState.hostOS === "android" ? editorState.androidResolutionMode : "",
      linuxScaleMode: editorState.hostOS === "linux" ? normalizeLinuxScaleModeJS(editorState.linuxScaleMode) : "",
      fullscreen: editorState.fullscreen,
      width: editorState.width,
      height: editorState.height,
      scalePercent: editorState.scalePercent,
      redirectAudio: document.getElementById("reAudioCheck").checked,
      audioVolume: clampAudioVolumeJS(editorState.audioVolume),
      muteWhenUnfocused: Boolean(document.getElementById("reMuteWhenUnfocusedCheck")?.checked),
      redirectMicrophone: !isStream && document.getElementById("reMicrophoneCheck").checked,
      microphoneCodec: normalizeMicCodecJS(editorState.microphoneCodec),
      showMicFloatingButton: Boolean(document.getElementById("reShowMicFloatingCheck")?.checked),
      redirectClipboard: document.getElementById("reClipCheck").checked,
      dynamicResolution: document.getElementById("reDynResCheck").checked,
      interceptSystemKeys: document.getElementById("reInterceptKeysCheck").checked,
      streamFps: editorState.streamFps,
      targetBitrateMbps: editorState.targetBitrateMbps,
      preferHevc: editorState.preferHevc,
      videoEncoder: normalizeRemoteVideoEncoderValue(editorState.videoEncoder),
      hostVideoEncoders: editorState.hostVideoEncoders?.detected ? editorState.hostVideoEncoders : undefined,
      useVirtualDisplay: document.getElementById("reVirtualDisplayCheck").checked,
      privacyScreen: document.getElementById("rePrivacyScreenCheck").checked,
      autoUnlockWindows: document.getElementById("reAutoUnlockCheck").checked,
      lockOnDisconnect: document.getElementById("reLockOnDisconnectCheck").checked,
      blockHostInput: document.getElementById("reBlockHostInputCheck").checked,
      androidKeepUnlocked: editorState.hostOS === "android" && Boolean(editorState.androidKeepUnlocked),
      androidDimScreen: editorState.hostOS === "android" && Boolean(editorState.androidDimScreen),
      androidBottomNav: editorState.hostOS === "android" && Boolean(editorState.androidBottomNav),
    };
    try {
      const next = await appApi().SaveRemoteProfile(payload);
      currentClientSnap = next;
      renderRemoteClientUI(next);
      closeRemoteEditorModal();
      void probeRemoteHosts(true);
      showToast("已保存远端设备配置");
    } catch (err) {
      showToast(`保存失败：${err?.message || err}`, true);
    } finally {
      btn.disabled = false;
    }
  };

  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") {
      if (!document.getElementById("uninstallAppConfirmModal")?.classList.contains("hidden")) {
        if (!uninstallInFlight) {
          closeUninstallAppConfirmModal();
        }
        return;
      }
      if (!document.getElementById("stopServiceConfirmModal")?.classList.contains("hidden")) {
        closeStopServiceConfirmModal();
        return;
      }
      if (!document.getElementById("takeoverConfirmModal")?.classList.contains("hidden")) {
        closeTakeoverConfirmModal();
        return;
      }
      if (!document.getElementById("remoteEditorModal")?.classList.contains("hidden")) {
        closeRemoteEditorModal();
        return;
      }
      if (!document.getElementById("deviceDetailModal")?.classList.contains("hidden")) {
        closeDeviceDetailCardModal();
        return;
      }
      closePairRemoteModal();
      closeVddGuideModal();
      if (pendingDockOpenPaths.length > 0 && !isAnyBlockingModalOpen()) {
        clearPendingDockOpenFiles();
      }
    }
  });
}

function isUiVisibleForPolling() {
  return windowVisible && !document.hidden;
}

function clearPollTimer() {
  if (pollTimer) {
    clearTimeout(pollTimer);
    pollTimer = null;
  }
}

function scheduleNextPoll(delayMs = null) {
  clearPollTimer();
  const uiVisible = isUiVisibleForPolling();
  const hasActiveSession = getActiveSessions().length > 0;
  if (!uiVisible && !hasActiveSession) {
    // Window is hidden in system tray and no remote session is active: zero idle polling.
    return;
  }
  const waitMs = delayMs != null ? delayMs : (pfModalProfileId || dmModalProfileId ? 1500 : (uiVisible ? 3000 : 2500));
  pollTimer = setTimeout(() => {
    void runPollCycle(false);
  }, waitMs);
}

async function runPollCycle(forceInitial = false) {
  clearPollTimer();
  if (pollInFlight) {
    scheduleNextPoll(600);
    return;
  }
  const uiVisible = isUiVisibleForPolling();
  const hasActiveSession = getActiveSessions().length > 0;
  if (!forceInitial && !uiVisible && !hasActiveSession) {
    return;
  }
  pollInFlight = true;
  try {
    if (forceInitial || uiVisible) {
      await refreshSnapshot(false);
    }
    if (uiVisible && (extendOpen || extendStatus?.active)) {
      await refreshExtendStatus(false);
    }
    if (forceInitial || uiVisible || hasActiveSession) {
      await refreshClientSnapshot();
    }
    if (uiVisible && isRemoteTabActive()) {
      void probeRemoteHosts(forceInitial);
    }
    if (uiVisible && (isFilesTabActive() || fileActiveTaskCount > 0)) {
      void refreshFileTransferQueue();
    }
  } finally {
    pollInFlight = false;
    scheduleNextPoll();
  }
}

async function bootstrap() {
  const api = appApi();
  if (!api) {
    setTimeout(bootstrap, 30);
    return;
  }
  initLinuxTitlebar();
  await initUITheme(api);
  await initUIFont(api);
  wireEvents();
  try {
    const savedTab = localStorage.getItem("ldq_active_tab");
    if (savedTab) {
      switchTab(savedTab);
    }
  } catch {
    // Ignore storage error.
  }
  if (api.IsWindowVisible) {
    try {
      windowVisible = Boolean(await api.IsWindowVisible());
    } catch {
      windowVisible = true;
    }
  }
  window.runtime?.EventsOn?.("ldq:visibility", (vis) => {
    windowVisible = Boolean(vis);
    if (isUiVisibleForPolling()) {
      void runPollCycle(true);
    } else {
      scheduleNextPoll();
    }
  });
  window.runtime?.EventsOn?.("ldq:remote-hosts-updated", (snap) => {
    if (snap) {
      currentClientSnap = snap;
      renderRemoteClientUI(snap);
      if (Array.isArray(snap.peerUnpairedNames) && snap.peerUnpairedNames.length > 0) {
        if (detailCardProfileId && !findRemoteProfileById(detailCardProfileId, snap)) {
          closeDeviceDetailCardModal();
        }
        if (pfModalProfileId && !findRemoteProfileById(pfModalProfileId, snap)) {
          closePortForwardModal();
        }
        if (dmModalProfileId && !findRemoteProfileById(dmModalProfileId, snap)) {
          closeDiskMountModal();
        }
        if (editingRemoteProfileId && !findRemoteProfileById(editingRemoteProfileId, snap)) {
          closeRemoteEditorModal();
        }
        showToast(`对方已解除配对，已自动移除：${snap.peerUnpairedNames.join("、")}`);
        void refreshSnapshot(false);
      }
    }
  });
  window.runtime?.EventsOn?.("ldq:extend-category", (cat) => {
    extendSubmenuCategory = cat || "";
  });
  window.runtime?.EventsOn?.("ldq:extend-state", (ext) => {
    if (!ext) return;
    extendStatus = ext;
    if (!ext.active) {
      extendSubmenuCategory = "";
    }
    renderExtendBadge(ext);
    if (extendOpen) {
      renderExtendPopover();
    }
  });
  window.runtime?.EventsOn?.("ldq:extend-toast", (msg) => {
    if (msg) showToast(String(msg), false);
  });
  window.runtime?.EventsOn?.("ldq:extend-error", (msg) => {
    if (msg) showToast(String(msg), true);
  });
  window.runtime?.EventsOn?.("ldq:update-state", (st) => {
    if (st) renderAppUpdateUI(st);
  });
  window.runtime?.EventsOn?.("ldq:dashboard-refresh", () => {
    void refreshSnapshot(false);
  });
  window.runtime?.EventsOn?.("ldq:switch_tab", (tab) => {
    if (tab) switchTab(String(tab));
  });
  window.runtime?.EventsOn?.("ldq:tray-toast", (ev) => {
    if (ev?.message) showToast(String(ev.message), Boolean(ev.isError));
  });
  window.runtime?.EventsOn?.("open_file_transfer", (ev) => {
    void handleOpenFileTransferEvent(ev?.peerId || "");
  });
  window.runtime?.EventsOn?.("file_os_drop", (ev) => {
    void handleWailsOSFileDrop(ev);
  });
  window.runtime?.EventsOn?.("ldq:dock-open-files", (paths) => {
    setPendingDockOpenFiles(paths);
  });
  window.runtime?.EventsOn?.("ldq:quick-send-event", (ev) => {
    handleQuickSendEvent(ev);
  });
  window.runtime?.EventsOn?.("file_remote_synced", (ev) => {
    handleRemoteFileSyncedEvent(ev);
  });
  document.getElementById("cancelDockPendingFilesBtn")?.addEventListener("click", () => {
    clearPendingDockOpenFiles();
  });
  if (api.ConsumePendingDockOpenFiles) {
    try {
      const dockFiles = await api.ConsumePendingDockOpenFiles();
      if (Array.isArray(dockFiles) && dockFiles.length > 0) {
        setPendingDockOpenFiles(dockFiles);
      }
    } catch {
      // Ignore startup pending dock files failure.
    }
  }
  initGlobalClipboardQuickSendPaste();
  void refreshAppUpdateStatus();
  document.addEventListener("visibilitychange", () => {
    if (isUiVisibleForPolling()) {
      void runPollCycle(true);
    } else {
      scheduleNextPoll();
    }
  });

  if (isUiVisibleForPolling()) {
    await refreshSnapshot(true);
    await refreshClientSnapshot();
    if (isRemoteTabActive()) {
      void probeRemoteHosts(true);
    }
    scheduleNextPoll();
  } else {
    // Minimized to tray on launch: keep backend idle once client list metadata is warm.
    await refreshClientSnapshot();
    scheduleNextPoll();
  }
}

function saveExtendPlacement(place) {
  extendPlacement = place || "right";
  try {
    localStorage.setItem("ldq_extend_placement", extendPlacement);
  } catch {
    // Ignore storage error.
  }
}

function renderExtendBadge(ext) {
  const active = ext?.active;
  const connected = active?.state === "connected";
  const inviting = active?.state === "inviting";
  const hdrBtn = document.getElementById("extendHeaderBtn");
  const hdrText = document.getElementById("extendHeaderText");
  const activePill = document.getElementById("extendActivePill");
  if (activePill) {
    activePill.classList.toggle("hidden", !connected && !inviting);
    activePill.textContent = inviting ? "连接中" : "已连接";
  }
  if (hdrBtn) {
    hdrBtn.classList.toggle("is-active-pop", extendOpen || connected || inviting);
  }
  if (hdrText) {
    hdrText.textContent = connected ? "无线副屏 · 已连接" : (inviting ? "无线副屏 · 连接中" : "无线副屏");
  }
}

function positionExtendPopover() {
  const pop = document.getElementById("extendPopover");
  const btn = document.getElementById("extendHeaderBtn");
  if (!pop || !btn || !extendOpen) return;
  const rect = btn.getBoundingClientRect();
  if (rect.width <= 0 && rect.height <= 0) return;

  const margin = 12;
  const cardW = 248;
  const anchorLeft = Math.round(
    Math.max(margin, Math.min(rect.left, window.innerWidth - cardW - margin))
  );
  const anchorTop = Math.round(
    Math.max(margin, Math.min(rect.bottom + 8, window.innerHeight - 320))
  );

  pop.style.left = `${anchorLeft}px`;
  pop.style.top = `${anchorTop}px`;
  pop.style.right = "auto";
}

function syncNativeExtendCascade(ext) {
  if (normalizeHostOSClient(currentSnapshot?.hostOs) !== "windows") {
    return false;
  }
  const api = appApi();
  if (!api?.SyncExtendCascadeMenu) {
    return false;
  }
  const active = ext?.active || null;
  const cardRect = document.querySelector("#extendPopover .extend-popover-card")?.getBoundingClientRect();
  const activeRowRect = document.querySelector("#extendOnlineList .extend-dev-item.is-active-extend")?.getBoundingClientRect();
  const clearCat = extendClearCategoryOnce;
  extendClearCategoryOnce = false;
  void api.SyncExtendCascadeMenu({
    visible: Boolean(extendOpen && active && active.state === "connected"),
    activeCategory: extendSubmenuCategory || "",
    clearCategory: clearCat,
    cardRightCss: cardRect ? cardRect.right : 0,
    anchorTopCss: activeRowRect ? activeRowRect.top : (cardRect ? cardRect.top + 84 : 140),
    viewportWidthCss: window.innerWidth || 1020,
    viewportHeightCss: window.innerHeight || 680,
    status: ext || null,
  });
  return true;
}

function stopExtendMoveWatch() {
  if (extendMoveWatchTimer) {
    clearInterval(extendMoveWatchTimer);
    extendMoveWatchTimer = null;
  }
}

function startExtendMoveWatch() {
  stopExtendMoveWatch();
  extendLastWindowPos = `${window.screenX},${window.screenY}`;
  extendMoveWatchTimer = setInterval(() => {
    if (!extendOpen) {
      stopExtendMoveWatch();
      return;
    }
    const cur = `${window.screenX},${window.screenY}`;
    if (cur !== extendLastWindowPos) {
      extendLastWindowPos = cur;
      positionExtendPopover();
      syncNativeExtendCascade(extendStatus || currentSnapshot?.extendDisplay);
    }
  }, 120);
}

async function refreshExtendStatus(showError = false, { notifyIfRemoteControlled = false } = {}) {
  const api = appApi();
  if (!api?.GetExtendDisplayStatus) return null;
  try {
    const ext = await api.GetExtendDisplayStatus();
    extendStatus = ext;
    if (currentSnapshot && typeof currentSnapshot === "object") {
      currentSnapshot.remoteControlled = Boolean(ext?.remoteControlled);
    }
    if (ext?.active?.options?.placement) {
      saveExtendPlacement(ext.active.options.placement);
    }
    if (ext?.remoteControlled) {
      const wasOpen = extendOpen;
      if (wasOpen) {
        openExtendPopover(false);
      } else {
        renderExtendBadge(ext);
      }
      if (notifyIfRemoteControlled || wasOpen) {
        showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
      }
      return ext;
    }
    renderExtendBadge(ext);
    if (extendOpen) {
      renderExtendPopover();
    }
    return ext;
  } catch (err) {
    if (showError) {
      showToast(`刷新无线副屏状态失败：${err?.message || err}`, true);
    }
    return null;
  }
}

function openExtendPopover(force, { skipRefresh = false } = {}) {
  const pop = document.getElementById("extendPopover");
  if (!pop) return;
  const next = force !== undefined ? Boolean(force) : !extendOpen;
  if (next && isHostRemoteControlled()) {
    extendOpen = false;
    pop.classList.add("hidden");
    extendSubmenuCategory = "";
    stopExtendMoveWatch();
    document.getElementById("extendSubmenu")?.classList.add("hidden");
    document.getElementById("extendDetailMenu")?.classList.add("hidden");
    appApi()?.HideExtendCascadeMenu?.();
    renderExtendBadge(extendStatus || currentSnapshot?.extendDisplay);
    showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
    return;
  }
  extendOpen = next;
  pop.classList.toggle("hidden", !next);
  if (!next) {
    extendSubmenuCategory = "";
    stopExtendMoveWatch();
    document.getElementById("extendSubmenu")?.classList.add("hidden");
    document.getElementById("extendDetailMenu")?.classList.add("hidden");
    appApi()?.HideExtendCascadeMenu?.();
  } else {
    renderExtendPopover();
    startExtendMoveWatch();
    if (!skipRefresh) {
      void refreshExtendStatus(false, { notifyIfRemoteControlled: true });
    }
  }
  renderExtendBadge(extendStatus || currentSnapshot?.extendDisplay);
}

async function handleExtendHeaderClick() {
  if (extendOpen) {
    openExtendPopover(false);
    return;
  }
  if (extendHeaderCheckInFlight) return;
  const api = appApi();
  if (api?.GetExtendDisplayStatus) {
    extendHeaderCheckInFlight = true;
    try {
      const ext = await refreshExtendStatus(false, { notifyIfRemoteControlled: false });
      if (ext?.remoteControlled || (!ext && isHostRemoteControlled())) {
        showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
        return;
      }
      openExtendPopover(true, { skipRefresh: Boolean(ext) });
      return;
    } finally {
      extendHeaderCheckInFlight = false;
    }
  }
  if (isHostRemoteControlled()) {
    showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
    return;
  }
  openExtendPopover(true);
}

function makeExtendMenuButton(label, activeDot, rightArrow, onClick) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "extend-menu-item";
  const left = document.createElement("span");
  left.className = "extend-menu-label";
  const dot = document.createElement("span");
  dot.className = "extend-dot-slot";
  dot.textContent = activeDot ? "•" : "";
  const txt = document.createElement("span");
  txt.textContent = label;
  left.appendChild(dot);
  left.appendChild(txt);
  btn.appendChild(left);
  if (rightArrow) {
    const arr = document.createElement("span");
    arr.className = "extend-arrow";
    arr.textContent = rightArrow;
    btn.appendChild(arr);
  }
  btn.onclick = onClick;
  return btn;
}

function renderExtendDetailMenu() {
  const detail = document.getElementById("extendDetailMenu");
  if (!detail) return;
  const active = extendStatus?.active;
  if (!active || !extendSubmenuCategory) {
    detail.classList.add("hidden");
    detail.innerHTML = "";
    return;
  }
  detail.innerHTML = "";
  detail.classList.remove("hidden");
  const opts = active.options || {};
  const natW = active.nativeWidth || 1920;
  const natH = active.nativeHeight || 1080;

  if (extendSubmenuCategory === "display") {
    const orientedNatW = opts.orientation === "portrait" ? Math.min(natW, natH) : Math.max(natW, natH);
    const orientedNatH = opts.orientation === "portrait" ? Math.max(natW, natH) : Math.min(natW, natH);
    detail.appendChild(
      makeExtendMenuButton(
        `跟随副屏显示屏 (${orientedNatW} × ${orientedNatH})`,
        Boolean(opts.nativeMode),
        "",
        () => handleExtendUpdate({
          width: orientedNatW,
          height: orientedNatH,
          nativeMode: true,
        })
      )
    );
    const presets = [
      [1920, 1080],
      [2560, 1440],
      [2560, 1600],
      [3840, 2160],
    ];
    presets.forEach(([pw, ph]) => {
      const rw = opts.orientation === "portrait" ? ph : pw;
      const rh = opts.orientation === "portrait" ? pw : ph;
      const isCur = !opts.nativeMode && opts.width === rw && opts.height === rh;
      detail.appendChild(
        makeExtendMenuButton(`${rw} × ${rh}`, isCur, "", () =>
          handleExtendUpdate({ width: rw, height: rh, nativeMode: false })
        )
      );
    });
    const div = document.createElement("div");
    div.className = "extend-divider";
    detail.appendChild(div);
    [
      [100, "缩放 100%"],
      [125, "缩放 125% (推荐)"],
      [150, "缩放 150%"],
      [175, "缩放 175%"],
      [200, "缩放 200%"],
    ].forEach(([pct, label]) => {
      detail.appendChild(
        makeExtendMenuButton(label, (opts.scalePercent || 0) === pct, "", () =>
          handleExtendUpdate({ scalePercent: pct })
        )
      );
    });
  } else if (extendSubmenuCategory === "orientation") {
    const curOrient = opts.orientation === "portrait" ? "portrait" : "landscape";
    detail.appendChild(
      makeExtendMenuButton("横向", curOrient === "landscape", "", () =>
        handleExtendUpdate({ orientation: "landscape" })
      )
    );
    detail.appendChild(
      makeExtendMenuButton("纵向", curOrient === "portrait", "", () =>
        handleExtendUpdate({ orientation: "portrait" })
      )
    );
  } else if (extendSubmenuCategory === "quality") {
    const curFps = opts.fps || 60;
    [30, 60, 90, 120].forEach((fpsVal) => {
      detail.appendChild(
        makeExtendMenuButton(`${fpsVal} 帧`, curFps === fpsVal, "", () =>
          handleExtendUpdate({ fps: fpsVal })
        )
      );
    });
    const div = document.createElement("div");
    div.className = "extend-divider";
    detail.appendChild(div);
    const curMbps = opts.bitrateMbps || 14;
    [
      [10, "自动"],
      [8, "高清 8M"],
      [14, "超清 14M"],
      [30, "原画 30M"],
      [60, "60M"],
      [120, "120M"],
      [200, "200M"],
    ].forEach(([mbps, label]) => {
      detail.appendChild(
        makeExtendMenuButton(label, curMbps === mbps, "", () =>
          handleExtendUpdate({ bitrateMbps: mbps })
        )
      );
    });
  }
}

function renderExtendPopover() {
  const ext = extendStatus || currentSnapshot?.extendDisplay || {
    vddInstalled: Boolean(currentSnapshot?.vddInstalled),
    placement: extendPlacement,
    devices: [],
    active: null,
  };
  const vddOk = ext.vddInstalled !== undefined ? ext.vddInstalled : Boolean(currentSnapshot?.vddInstalled);
  const vddBanner = document.getElementById("extendVddBanner");
  if (vddBanner) {
    vddBanner.classList.toggle("hidden", vddOk);
  }

  const devices = Array.isArray(ext.devices) ? ext.devices : [];
  const active = ext.active || null;
  const onlineList = document.getElementById("extendOnlineList");
  const offlineList = document.getElementById("extendOfflineList");
  const submenuEl = document.getElementById("extendSubmenu");
  const offlineArrow = document.getElementById("extendOfflineArrow");

  if (onlineList) {
    onlineList.innerHTML = "";
    const onlineDevs = devices.filter((d) => d.online);
    if (onlineDevs.length === 0) {
      const empty = document.createElement("div");
      empty.className = "extend-empty-hint";
      empty.textContent = "暂无可连接设备，请在已配对平板或手机打开「LDQ远程」";
      onlineList.appendChild(empty);
    } else {
      onlineDevs.forEach((dev) => {
        const isActive = active && active.deviceFingerprint === dev.fingerprint;
        const row = document.createElement("button");
        row.type = "button";
        row.className = "extend-dev-item";
        row.disabled = !vddOk && !isActive;

        const left = document.createElement("div");
        left.className = "extend-dev-left";
        left.innerHTML = `<span class="device-os-badge">${deviceSvgIcon(resolveClientDeviceKind(dev))}</span>`;
        const nameEl = document.createElement("span");
        nameEl.className = "extend-dev-name";
        nameEl.textContent = dev.name || dev.shortFingerprint;
        left.appendChild(nameEl);
        if (dev.transport) {
          const routeTag = document.createElement("span");
          routeTag.className = "extend-dev-route";
          routeTag.textContent = dev.transport === "lan" ? "WLAN" : "中继";
          left.appendChild(routeTag);
        }
        row.appendChild(left);

        if (isActive) {
          row.classList.add("is-active-extend");
          const stEl = document.createElement("span");
          stEl.className = "extend-connected-label";
          stEl.textContent = active.state === "inviting" ? "连接中" : "已连接 ›";
          row.appendChild(stEl);
          row.onclick = () => {
            if (!extendSubmenuCategory) {
              extendSubmenuCategory = "display";
            } else {
              extendSubmenuCategory = "";
              extendClearCategoryOnce = true;
            }
            renderExtendPopover();
          };
        } else {
          row.onclick = () => handleExtendConnect(dev.fingerprint);
        }
        onlineList.appendChild(row);
      });
    }
  }

  if (offlineList && offlineArrow) {
    const offlineDevs = devices.filter((d) => !d.online);
    offlineArrow.textContent = extendOfflineExpanded ? "▾" : "›";
    offlineList.classList.toggle("hidden", !extendOfflineExpanded);
    offlineList.innerHTML = "";
    if (extendOfflineExpanded) {
      if (offlineDevs.length === 0) {
        const empty = document.createElement("div");
        empty.className = "extend-empty-hint";
        empty.textContent = "无离线已配对设备";
        offlineList.appendChild(empty);
      } else {
        offlineDevs.forEach((dev) => {
          const row = document.createElement("button");
          row.type = "button";
          row.className = "extend-dev-item";
          row.disabled = true;
          const left = document.createElement("div");
          left.className = "extend-dev-left";
          left.innerHTML = `<span class="device-os-badge">${deviceSvgIcon(resolveClientDeviceKind(dev))}</span>`;
          const nameEl = document.createElement("span");
          nameEl.className = "extend-dev-name";
          nameEl.textContent = dev.name || dev.shortFingerprint;
          left.appendChild(nameEl);
          const offLabel = document.createElement("span");
          offLabel.className = "muted";
          offLabel.textContent = "未在线";
          row.appendChild(left);
          row.appendChild(offLabel);
          offlineList.appendChild(row);
        });
      }
    }
  }

  if (extendOpen) {
    positionExtendPopover();
  }
  const handledNatively = syncNativeExtendCascade(ext);
  if (submenuEl) {
    if (handledNatively) {
      submenuEl.classList.add("hidden");
      document.getElementById("extendDetailMenu")?.classList.add("hidden");
    } else {
      const showSub = Boolean(active && active.state === "connected");
      submenuEl.classList.toggle("hidden", !showSub);
      submenuEl.querySelectorAll(".extend-menu-item[data-sub]").forEach((btn) => {
        btn.classList.toggle("active", btn.dataset.sub === extendSubmenuCategory);
      });
      if (showSub) {
        renderExtendDetailMenu();
      } else {
        document.getElementById("extendDetailMenu")?.classList.add("hidden");
      }
    }
  }
}

async function handleExtendConnect(fp) {
  if (isHostRemoteControlled()) {
    openExtendPopover(false);
    showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
    return;
  }
  const api = appApi();
  if (!api?.ConnectExtendDisplay) return;
  try {
    const ext = await api.ConnectExtendDisplay(fp, extendPlacement);
    extendStatus = ext;
    extendSubmenuCategory = "display";
    renderExtendBadge(ext);
    renderExtendPopover();
    showToast("已向移动设备发起无线副屏邀请");
  } catch (err) {
    const msg = String(err?.message || err);
    if (msg.includes(EXTEND_REMOTE_CONTROL_BLOCK_MSG)) {
      if (currentSnapshot && typeof currentSnapshot === "object") {
        currentSnapshot.remoteControlled = true;
      }
      if (extendStatus && typeof extendStatus === "object") {
        extendStatus.remoteControlled = true;
      }
      openExtendPopover(false);
      showToast(EXTEND_REMOTE_CONTROL_BLOCK_MSG, true);
      return;
    }
    showToast(`发起无线副屏失败：${msg}`, true);
  }
}

async function handleExtendUpdate(opts) {
  const api = appApi();
  if (!api?.UpdateExtendDisplay) return;
  try {
    if (opts.placement) {
      saveExtendPlacement(opts.placement);
    }
    const ext = await api.UpdateExtendDisplay(opts);
    extendStatus = ext;
    renderExtendBadge(ext);
    renderExtendPopover();
  } catch (err) {
    showToast(`更新无线副屏设置失败：${err?.message || err}`, true);
  }
}

async function handleExtendDisconnect() {
  const api = appApi();
  if (!api?.DisconnectExtendDisplay) return;
  try {
    const ext = await api.DisconnectExtendDisplay();
    extendStatus = ext;
    extendSubmenuCategory = "";
    renderExtendBadge(ext);
    renderExtendPopover();
    showToast("已断开无线副屏");
  } catch (err) {
    showToast(`断开无线副屏失败：${err?.message || err}`, true);
  }
}

function wireExtendEvents() {
  document.getElementById("extendHeaderBtn")?.addEventListener("click", (ev) => {
    ev.stopPropagation();
    void handleExtendHeaderClick();
  });
  document.getElementById("extendRefreshBtn")?.addEventListener("click", (ev) => {
    ev.stopPropagation();
    void refreshExtendStatus(true);
  });
  document.getElementById("extendOfflineToggle")?.addEventListener("click", () => {
    extendOfflineExpanded = !extendOfflineExpanded;
    renderExtendPopover();
  });
  document.getElementById("extendInstallVddBtn")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    try {
      btn.disabled = true;
      const snap = await appApi().ControlService("install_vdd");
      currentSnapshot = snap;
      renderStatusOverview(snap);
      await refreshExtendStatus(false);
      showToast("虚拟显示器驱动已就绪");
    } catch (err) {
      const errMsg = err?.message || String(err);
      if (!openVddGuideModal(errMsg)) {
        showToast(`安装虚拟显示器驱动失败：${errMsg}`, true);
      }
    } finally {
      btn.disabled = false;
    }
  });
  document.getElementById("extendDisplaySettingsBtn")?.addEventListener("click", async () => {
    const api = appApi();
    if (!api?.OpenWindowsDisplaySettings) return;
    try {
      await api.OpenWindowsDisplaySettings();
    } catch (err) {
      showToast(`打开系统显示设置失败：${err?.message || err}`, true);
    }
  });
  document.querySelectorAll("#extendSubmenu .extend-menu-item[data-sub]").forEach((btn) => {
    const activate = () => {
      extendSubmenuCategory = btn.dataset.sub || "";
      renderExtendPopover();
    };
    btn.addEventListener("mouseenter", activate);
    btn.addEventListener("click", activate);
  });
  document.getElementById("extendDisconnectBtn")?.addEventListener("click", () => {
    void handleExtendDisconnect();
  });
  const outsideHelper = window.LdqModalBackdrop;
  if (outsideHelper?.bindOutsideClickDismiss) {
    outsideHelper.bindOutsideClickDismiss({
      doc: document,
      isOpen: () => extendOpen,
      isInside: (target) => {
        const pop = document.getElementById("extendPopover");
        const hdrBtn = document.getElementById("extendHeaderBtn");
        return Boolean(pop?.contains(target) || hdrBtn?.contains(target));
      },
      onClose: () => openExtendPopover(false),
    });
  } else {
    document.addEventListener("click", (ev) => {
      if (!extendOpen) return;
      const pop = document.getElementById("extendPopover");
      const hdrBtn = document.getElementById("extendHeaderBtn");
      if (pop?.contains(ev.target) || hdrBtn?.contains(ev.target)) {
        return;
      }
      openExtendPopover(false);
    });
  }
  window.addEventListener("resize", () => {
    if (extendOpen) {
      positionExtendPopover();
      syncNativeExtendCascade(extendStatus || currentSnapshot?.extendDisplay);
    }
  });
  window.addEventListener("blur", () => {
    if (extendOpen) {
      openExtendPopover(false);
    }
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && extendOpen) {
      openExtendPopover(false);
    }
  });
}

function formatByteSize(bytes) {
  const n = Number(bytes || 0);
  if (n <= 0) return "";
  if (n >= 1048576) return `${(n / 1048576).toFixed(1)} MB`;
  if (n >= 1024) return `${Math.round(n / 1024)} KB`;
  return `${n} B`;
}

function renderAppUpdateUI(st) {
  if (!st || typeof st !== "object") return;
  currentUpdateStatus = st;

  const pill = document.getElementById("sidebarUpdatePill");
  const metaLine = document.getElementById("updateMetaLine");
  const statusTag = document.getElementById("updateStatusTag");
  const statusDesc = document.getElementById("updateStatusDesc");
  const notesBox = document.getElementById("updateNotesBox");
  const progWrap = document.getElementById("updateProgressWrap");
  const progBar = document.getElementById("updateProgressBar");
  const progText = document.getElementById("updateProgressText");
  const checkBtn = document.getElementById("checkUpdateBtn");
  const installBtn = document.getElementById("installUpdateBtn");
  const mirrorInput = document.getElementById("updateMirrorInput");

  const modeLabel = st.installMode === "installer" ? "安装版" : "便携版";
  if (metaLine) {
    metaLine.textContent = `当前版本 v${st.currentVersion || "0.1.0"} · ${st.arch || "amd64"} (${modeLabel})`;
  }
  if (mirrorInput && !updateMirrorInitialized) {
    mirrorInput.value = st.mirrorPrefix || "";
    updateMirrorInitialized = true;
  }
  const uninstallBtn = document.getElementById("uninstallAppBtn");
  if (uninstallBtn) {
    uninstallBtn.disabled = Boolean(st.downloading || st.installing || uninstallInFlight);
  }
  const toggleMirrorBtn = document.getElementById("toggleUpdateMirrorBtn");
  const resetMirrorBtn = document.getElementById("resetUpdateMirrorBtn");
  if (toggleMirrorBtn) {
    toggleMirrorBtn.textContent = st.mirrorPrefix ? "自定义源 · 已启用" : "自定义源";
  }
  if (resetMirrorBtn) {
    resetMirrorBtn.classList.toggle("hidden", !st.mirrorPrefix);
  }

  if (pill) {
    if (st.hasUpdate && st.latestVersion) {
      pill.textContent = `发现新版 v${st.latestVersion}`;
      pill.classList.remove("hidden");
    } else {
      pill.classList.add("hidden");
    }
  }

  const busy = Boolean(st.checking || st.downloading || st.installing);
  if (checkBtn) {
    checkBtn.disabled = busy;
    checkBtn.textContent = st.checking ? "检查中..." : "检查更新";
  }

  if (installBtn) {
    installBtn.classList.toggle("hidden", !st.hasUpdate);
    installBtn.disabled = busy || !st.downloadUrl;
    if (st.installing) {
      installBtn.textContent = "正在应用更新...";
    } else if (st.downloading) {
      installBtn.textContent = `下载中 ${st.progressPct || 0}%`;
    } else {
      const sizeStr = formatByteSize(st.packageSize);
      installBtn.textContent = sizeStr ? `立即更新 (${sizeStr})` : "立即更新并重启";
    }
  }

  if (progWrap && progBar && progText) {
    const showProg = Boolean(st.downloading || st.installing);
    progWrap.classList.toggle("hidden", !showProg);
    const pct = st.installing ? 100 : Math.max(0, Math.min(100, Number(st.progressPct || 0)));
    progBar.style.width = `${pct}%`;
    if (st.installing) {
      progText.textContent = "校验完成，正在准备并应用更新...";
    } else if (st.totalBytes > 0) {
      progText.textContent = `${pct}% (${formatByteSize(st.downloadedBytes)} / ${formatByteSize(st.totalBytes)})`;
    } else {
      progText.textContent = `${pct}%`;
    }
  }

  if (statusTag && statusDesc) {
    if (st.checking) {
      statusTag.textContent = "检查中";
      statusTag.className = "tag";
      statusDesc.textContent = "正在自动选择加速通道检查更新...";
    } else if (st.error) {
      statusTag.textContent = "检查失败";
      statusTag.className = "tag tag-warn";
      statusDesc.textContent = st.error;
    } else if (st.hasUpdate) {
      statusTag.textContent = `可更新 v${st.latestVersion}`;
      statusTag.className = "tag tag-success";
      const timeStr = st.publishedAt ? ` · ${st.publishedAt.slice(0, 10)}` : "";
      statusDesc.textContent = `检测到新版本 v${st.latestVersion}${timeStr}（${st.packageName || "待下载"}）`;
    } else if (st.lastCheckedAtMs > 0) {
      statusTag.textContent = "已是最新";
      statusTag.className = "tag tag-success";
      statusDesc.textContent = `当前已是最新稳定版本（上次检查：${formatTimeMs(st.lastCheckedAtMs)}）`;
    } else {
      statusTag.textContent = "待检查";
      statusTag.className = "tag";
      statusDesc.textContent = "已内置公共加速线路并自动切换，点击即可检查更新";
    }
  }

  if (notesBox) {
    const notes = String(st.releaseNotes || "").trim();
    if (notes && typeof renderReleaseNotesMarkdownHtml === "function") {
      notesBox.innerHTML = renderReleaseNotesMarkdownHtml(notes);
    } else {
      notesBox.textContent = notes;
    }
    notesBox.classList.toggle("hidden", !st.hasUpdate || !notes);
  }
}

async function refreshAppUpdateStatus() {
  const api = appApi();
  if (!api?.GetAppUpdateStatus) return;
  try {
    const st = await api.GetAppUpdateStatus();
    renderAppUpdateUI(st);
  } catch {
    // Ignore status init failure.
  }
}

function wireUpdateEvents() {
  document.getElementById("sidebarUpdatePill")?.addEventListener("click", () => {
    switchTab("advanced");
    document.getElementById("updateSettingsCard")?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  });

  document.getElementById("checkUpdateBtn")?.addEventListener("click", async () => {
    const api = appApi();
    if (!api?.CheckAppUpdate) return;
    try {
      const st = await api.CheckAppUpdate(true);
      renderAppUpdateUI(st);
      if (st.hasUpdate) {
        showToast(`发现新版本 v${st.latestVersion}`);
      } else {
        showToast("当前已是最新版本");
      }
    } catch (err) {
      showToast(`检查更新失败：${err?.message || err}`, true);
    }
  });

  document.getElementById("installUpdateBtn")?.addEventListener("click", async () => {
    const api = appApi();
    if (!api?.InstallAppUpdate) return;
    try {
      const st = await api.InstallAppUpdate();
      renderAppUpdateUI(st);
    } catch (err) {
      showToast(`更新失败：${err?.message || err}`, true);
    }
  });

  document.getElementById("updateNotesBox")?.addEventListener("click", (e) => {
    const link = e.target?.closest?.("a[data-md-href]");
    if (!link) return;
    e.preventDefault();
    const href = String(link.getAttribute("data-md-href") || "").trim();
    if (!/^https?:\/\//i.test(href)) return;
    if (window.runtime?.BrowserOpenURL) {
      window.runtime.BrowserOpenURL(href);
    }
  });

  document.getElementById("openReleasePageBtn")?.addEventListener("click", async () => {
    const api = appApi();
    if (!api?.OpenUpdateReleasePage) return;
    try {
      await api.OpenUpdateReleasePage();
    } catch (err) {
      showToast(`打开发布页失败：${err?.message || err}`, true);
    }
  });

  document.getElementById("toggleUpdateMirrorBtn")?.addEventListener("click", () => {
    updateAdvancedOpen = !updateAdvancedOpen;
    document.getElementById("updateAdvancedBox")?.classList.toggle("hidden", !updateAdvancedOpen);
  });

  const applyUpdateMirror = async (rawValue) => {
    const api = appApi();
    const inp = document.getElementById("updateMirrorInput");
    if (!api?.SetUpdateMirrorPrefix || !inp) return;
    try {
      const st = await api.SetUpdateMirrorPrefix(String(rawValue || "").trim());
      inp.value = st.mirrorPrefix || "";
      updateMirrorInitialized = true;
      renderAppUpdateUI(st);
      showToast(st.mirrorPrefix ? "已优先使用自定义更新源" : "已恢复自动选择内置加速源");
    } catch (err) {
      showToast(`更新源设置失败：${err?.message || err}`, true);
    }
  };

  document.getElementById("saveUpdateMirrorBtn")?.addEventListener("click", () => {
    const inp = document.getElementById("updateMirrorInput");
    void applyUpdateMirror(inp ? inp.value : "");
  });

  document.getElementById("resetUpdateMirrorBtn")?.addEventListener("click", () => {
    void applyUpdateMirror("");
  });

  const meteredSel = document.getElementById("meteredModeSelect");
  if (meteredSel) {
    const api = appApi();
    if (api?.GetMeteredMode) {
      Promise.resolve(api.GetMeteredMode())
        .then((mode) => {
          const norm = ["auto", "on", "off"].includes(String(mode || "").toLowerCase()) ? String(mode).toLowerCase() : "auto";
          meteredSel.value = norm;
        })
        .catch(() => {});
    }
    meteredSel.addEventListener("change", async () => {
      const apiNow = appApi();
      if (!apiNow?.SetMeteredMode) return;
      try {
        const applied = await apiNow.SetMeteredMode(meteredSel.value);
        meteredSel.value = applied || "auto";
        showToast(
          applied === "on"
            ? "已强制开启蜂窝/热点保守模式"
            : applied === "off"
              ? "已关闭蜂窝/热点保守模式"
              : "已设为自动识别蜂窝/计费热点"
        );
      } catch (err) {
        showToast(`设置失败：${err?.message || err}`, true);
      }
    });
  }

  document.getElementById("uninstallAppBtn")?.addEventListener("click", () => {
    if (uninstallInFlight) return;
    openUninstallAppConfirmModal();
  });
  document.getElementById("uninstallAppCancelBtn")?.addEventListener("click", () => {
    if (!uninstallInFlight) closeUninstallAppConfirmModal();
  });
  bindModalBackdropDismiss("uninstallAppConfirmModal", () => {
    if (!uninstallInFlight) closeUninstallAppConfirmModal();
  });
  document.getElementById("uninstallAppProceedBtn")?.addEventListener("click", () => {
    void executeUninstallApp();
  });
}

let uninstallInFlight = false;

function formatUninstallAppConfirmMessage() {
  if (isHostRemoteControlled()) {
    return "当前主机正在被远程控制。卸载会立即中断远程桌面连接，并停止移除 macOS 后台服务、开机自启项以及 LDQ 远程应用程序。是否确认卸载？";
  }
  return "卸载将停止并移除 LDQ 远程后台服务、开机/登录启动项以及 macOS 应用程序本体。是否确认卸载？";
}

function openUninstallAppConfirmModal() {
  const modal = document.getElementById("uninstallAppConfirmModal");
  const desc = document.getElementById("uninstallAppConfirmDesc");
  const purgeCheck = document.getElementById("uninstallPurgeDataCheck");
  const cancelBtn = document.getElementById("uninstallAppCancelBtn");
  const proceedBtn = document.getElementById("uninstallAppProceedBtn");
  if (!modal || !desc) return;
  desc.textContent = formatUninstallAppConfirmMessage();
  if (purgeCheck) {
    purgeCheck.checked = false;
    purgeCheck.disabled = false;
  }
  if (cancelBtn) cancelBtn.disabled = false;
  if (proceedBtn) {
    proceedBtn.disabled = false;
    proceedBtn.textContent = "确认卸载";
  }
  modal.classList.remove("hidden");
  cancelBtn?.focus({ preventScroll: true });
}

function closeUninstallAppConfirmModal() {
  if (uninstallInFlight) return;
  document.getElementById("uninstallAppConfirmModal")?.classList.add("hidden");
}

async function executeUninstallApp() {
  const api = appApi();
  if (!api?.UninstallApp || uninstallInFlight) return;
  const purgeCheck = document.getElementById("uninstallPurgeDataCheck");
  const cancelBtn = document.getElementById("uninstallAppCancelBtn");
  const proceedBtn = document.getElementById("uninstallAppProceedBtn");
  const uninstallBtn = document.getElementById("uninstallAppBtn");
  const purgeData = Boolean(purgeCheck?.checked);

  uninstallInFlight = true;
  if (purgeCheck) purgeCheck.disabled = true;
  if (cancelBtn) cancelBtn.disabled = true;
  if (proceedBtn) {
    proceedBtn.disabled = true;
    proceedBtn.textContent = "正在授权...";
  }
  if (uninstallBtn) uninstallBtn.disabled = true;

  try {
    await api.UninstallApp(purgeData);
    uninstallInFlight = false;
    closeUninstallAppConfirmModal();
    showToast("已启动卸载程序，应用即将退出");
  } catch (err) {
    uninstallInFlight = false;
    if (purgeCheck) purgeCheck.disabled = false;
    if (cancelBtn) cancelBtn.disabled = false;
    if (proceedBtn) {
      proceedBtn.disabled = false;
      proceedBtn.textContent = "确认卸载";
    }
    if (uninstallBtn) {
      uninstallBtn.disabled = Boolean(currentUpdateStatus?.downloading || currentUpdateStatus?.installing);
    }
    const msg = String(err?.message || err || "");
    if (msg.includes("已取消")) {
      closeUninstallAppConfirmModal();
      showToast(msg);
    } else {
      showToast(`卸载失败：${msg}`, true);
    }
  }
}

const UI_THEME_STORAGE_KEY = "ldq_ui_theme";
let uiThemeSystemListenerAttached = false;

function normalizeUIThemeMode(raw) {
  const clean = String(raw || "").trim().toLowerCase();
  if (clean === "light") return "light";
  if (clean === "system" || clean === "auto") return "system";
  return "dark";
}

function resolveEffectiveUITheme(mode) {
  const normalized = normalizeUIThemeMode(mode);
  if (normalized === "system") {
    return window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches
      ? "light"
      : "dark";
  }
  return normalized;
}

function renderUIThemeSelector(mode) {
  const normalized = normalizeUIThemeMode(mode);
  const group = document.getElementById("uiThemeSegmented");
  if (!group) return;
  group.querySelectorAll(".theme-seg-btn[data-theme-mode]").forEach((btn) => {
    const active = btn.dataset.themeMode === normalized;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-checked", active ? "true" : "false");
  });
}

function applyUIThemeLocally(mode) {
  const normalized = normalizeUIThemeMode(mode);
  const effective = resolveEffectiveUITheme(normalized);
  document.documentElement.dataset.theme = effective;
  document.documentElement.dataset.themeMode = normalized;
  document.documentElement.style.colorScheme = effective;
  try {
    localStorage.setItem(UI_THEME_STORAGE_KEY, normalized);
  } catch {
    // Ignore storage error.
  }
  renderUIThemeSelector(normalized);
  return normalized;
}

async function applyUIThemeMode(mode) {
  const normalized = applyUIThemeLocally(mode);
  const api = appApi();
  if (api?.SetUITheme) {
    try {
      await api.SetUITheme(normalized);
    } catch {
      // Native theme refresh failure should not block CSS theme switch.
    }
  }
}

function wireThemeEvents() {
  const group = document.getElementById("uiThemeSegmented");
  if (group) {
    group.querySelectorAll(".theme-seg-btn[data-theme-mode]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const target = btn.dataset.themeMode || "dark";
        void applyUIThemeMode(target);
      });
    });
  }
  renderUIThemeSelector(document.documentElement.dataset.themeMode || "dark");
}

async function initUITheme(api) {
  let saved = "dark";
  try {
    saved = localStorage.getItem(UI_THEME_STORAGE_KEY) || "dark";
  } catch {
    saved = "dark";
  }
  if (api?.GetUITheme) {
    try {
      const remoteMode = await api.GetUITheme();
      if (remoteMode) {
        saved = remoteMode;
      }
    } catch {
      // Fallback to localStorage value.
    }
  }
  applyUIThemeLocally(saved);
  if (!uiThemeSystemListenerAttached && window.matchMedia) {
    uiThemeSystemListenerAttached = true;
    const mq = window.matchMedia("(prefers-color-scheme: light)");
    const onSystemThemeChange = () => {
      if (normalizeUIThemeMode(document.documentElement.dataset.themeMode) === "system") {
        applyUIThemeLocally("system");
        void appApi()?.SetUITheme?.("system");
      }
    };
    if (typeof mq.addEventListener === "function") {
      mq.addEventListener("change", onSystemThemeChange);
    } else if (typeof mq.addListener === "function") {
      mq.addListener(onSystemThemeChange);
    }
  }
}

const UI_FONT_STORAGE_KEY = "ldq_ui_font";
const DEFAULT_UI_FONT_STACK = '-apple-system, BlinkMacSystemFont, "Segoe UI Variable", "Segoe UI", "Microsoft YaHei UI", sans-serif';
let currentUIFontFamily = "";
let installedSystemFonts = [];
let systemFontsLoaded = false;

function normalizeUIFontFamilyJS(raw) {
  return String(raw || "")
    .replace(/[\x00-\x1f\x7f"';{}\\/<>]/g, "")
    .trim()
    .slice(0, 128);
}

function buildFontStackWithOverride(family) {
  const clean = normalizeUIFontFamilyJS(family);
  if (!clean) return DEFAULT_UI_FONT_STACK;
  return `"${clean}", ${DEFAULT_UI_FONT_STACK}`;
}

function resolveUIFontDisplayLabel(family) {
  const clean = normalizeUIFontFamilyJS(family);
  if (!clean) return "跟随系统默认";
  const matched = installedSystemFonts.find(
    (it) => String(it?.family || "").toLowerCase() === clean.toLowerCase()
  );
  if (matched && matched.displayName && matched.displayName !== matched.family) {
    return `${matched.displayName} (${matched.family})`;
  }
  return matched?.displayName || clean;
}

function renderUIFontTrigger() {
  const triggerEl = document.getElementById("uiFontTriggerBtn");
  const labelEl = document.getElementById("uiFontCurrentLabel");
  const resetBtn = document.getElementById("uiFontResetBtn");
  const clean = normalizeUIFontFamilyJS(currentUIFontFamily);
  const label = resolveUIFontDisplayLabel(clean);
  if (labelEl) {
    labelEl.textContent = label;
  }
  if (triggerEl) {
    triggerEl.title = label;
  }
  if (resetBtn) {
    resetBtn.disabled = !clean;
  }
}

function renderUIFontMenuList(filterQuery = "") {
  const listEl = document.getElementById("uiFontMenuList");
  if (!listEl) return;
  const q = String(filterQuery || "").trim().toLowerCase();
  const activeLower = normalizeUIFontFamilyJS(currentUIFontFamily).toLowerCase();

  listEl.innerHTML = "";
  const appendOption = (family, displayName, subLabel) => {
    const btn = document.createElement("button");
    btn.type = "button";
    const famLower = String(family || "").toLowerCase();
    const isActive = famLower === activeLower;
    btn.className = "font-picker-option" + (isActive ? " active" : "");
    btn.setAttribute("role", "option");
    btn.setAttribute("aria-selected", isActive ? "true" : "false");

    const main = document.createElement("div");
    main.className = "font-picker-option-main";
    const nameEl = document.createElement("div");
    nameEl.className = "font-picker-option-name";
    nameEl.textContent = displayName;
    if (family) {
      nameEl.style.fontFamily = buildFontStackWithOverride(family);
    }
    main.appendChild(nameEl);
    if (subLabel) {
      const subEl = document.createElement("div");
      subEl.className = "font-picker-option-sub";
      subEl.textContent = subLabel;
      main.appendChild(subEl);
    }
    btn.appendChild(main);

    if (isActive) {
      const chk = document.createElement("span");
      chk.className = "font-picker-check";
      chk.textContent = "✓";
      btn.appendChild(chk);
    }

    btn.addEventListener("click", () => {
      closeUIFontMenu();
      void applyUIFontFamily(family);
    });
    listEl.appendChild(btn);
  };

  if (!q || "跟随系统默认 default system".includes(q)) {
    appendOption("", "跟随系统默认", "恢复系统原生字体栈");
  }

  let matchedCount = 0;
  for (const item of installedSystemFonts) {
    const fam = normalizeUIFontFamilyJS(item?.family || "");
    const disp = normalizeUIFontFamilyJS(item?.displayName || "") || fam;
    if (!fam) continue;
    if (q && !fam.toLowerCase().includes(q) && !disp.toLowerCase().includes(q)) {
      continue;
    }
    matchedCount++;
    appendOption(fam, disp, disp !== fam ? fam : "");
  }

  if (matchedCount === 0 && listEl.children.length === 0) {
    const emptyEl = document.createElement("div");
    emptyEl.className = "font-picker-empty";
    emptyEl.textContent = systemFontsLoaded ? "未找到匹配的字体" : "正在加载字体...";
    listEl.appendChild(emptyEl);
  }
}

function applyUIFontLocally(family) {
  const clean = normalizeUIFontFamilyJS(family);
  currentUIFontFamily = clean;
  if (clean) {
    document.documentElement.style.setProperty("--font-sans", buildFontStackWithOverride(clean));
  } else {
    document.documentElement.style.removeProperty("--font-sans");
  }
  try {
    if (clean) {
      localStorage.setItem(UI_FONT_STORAGE_KEY, clean);
    } else {
      localStorage.removeItem(UI_FONT_STORAGE_KEY);
    }
  } catch {
    // Ignore storage error.
  }
  renderUIFontTrigger();
  const menu = document.getElementById("uiFontMenuPanel");
  if (menu && !menu.classList.contains("hidden")) {
    const search = document.getElementById("uiFontSearchInput");
    renderUIFontMenuList(search?.value || "");
  }
  return clean;
}

async function applyUIFontFamily(family) {
  const clean = applyUIFontLocally(family);
  const api = appApi();
  if (api?.SetUIFont) {
    try {
      await api.SetUIFont(clean);
    } catch {
      // Ignore native sync error.
    }
  }
}

async function ensureSystemFontsLoaded(forceRefresh = false) {
  if (systemFontsLoaded && !forceRefresh) return installedSystemFonts;
  const api = appApi();
  if (!api?.ListSystemFonts) {
    systemFontsLoaded = true;
    return installedSystemFonts;
  }
  try {
    const list = await api.ListSystemFonts();
    installedSystemFonts = Array.isArray(list) ? list : [];
    systemFontsLoaded = true;
    renderUIFontTrigger();
    const menu = document.getElementById("uiFontMenuPanel");
    if (menu && !menu.classList.contains("hidden")) {
      const search = document.getElementById("uiFontSearchInput");
      renderUIFontMenuList(search?.value || "");
    }
  } catch {
    // Keep existing list on error.
  }
  return installedSystemFonts;
}

function closeUIFontMenu() {
  const menu = document.getElementById("uiFontMenuPanel");
  const trigger = document.getElementById("uiFontTriggerBtn");
  if (menu) menu.classList.add("hidden");
  if (trigger) trigger.setAttribute("aria-expanded", "false");
}

function toggleUIFontMenu() {
  const menu = document.getElementById("uiFontMenuPanel");
  const trigger = document.getElementById("uiFontTriggerBtn");
  const search = document.getElementById("uiFontSearchInput");
  if (!menu || !trigger) return;
  const opening = menu.classList.contains("hidden");
  if (!opening) {
    closeUIFontMenu();
    return;
  }
  menu.classList.remove("hidden");
  trigger.setAttribute("aria-expanded", "true");
  if (search) {
    search.value = "";
  }
  renderUIFontMenuList("");
  void ensureSystemFontsLoaded(true);
  if (search) {
    requestAnimationFrame(() => search.focus());
  }
}

function wireFontEvents() {
  const trigger = document.getElementById("uiFontTriggerBtn");
  const resetBtn = document.getElementById("uiFontResetBtn");
  const search = document.getElementById("uiFontSearchInput");
  const picker = document.getElementById("uiFontPicker");

  trigger?.addEventListener("click", (e) => {
    e.stopPropagation();
    toggleUIFontMenu();
  });
  resetBtn?.addEventListener("click", () => {
    closeUIFontMenu();
    void applyUIFontFamily("");
  });
  search?.addEventListener("input", () => {
    renderUIFontMenuList(search.value);
  });
  search?.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      e.stopPropagation();
      closeUIFontMenu();
      trigger?.focus();
    }
  });
  document.addEventListener("click", (e) => {
    if (picker && !picker.contains(e.target)) {
      closeUIFontMenu();
    }
  });
  renderUIFontTrigger();
}

async function initUIFont(api) {
  let saved = "";
  try {
    saved = localStorage.getItem(UI_FONT_STORAGE_KEY) || "";
  } catch {
    saved = "";
  }
  if (api?.GetUIFont) {
    try {
      const remoteFont = await api.GetUIFont();
      saved = remoteFont || "";
    } catch {
      // Fallback to localStorage value.
    }
  }
  applyUIFontLocally(saved);
  void ensureSystemFontsLoaded(false);
}

let linuxTitlebarInitialized = false;

function initLinuxTitlebar() {
  if (linuxTitlebarInitialized) return;
  if (document.documentElement.dataset.platform !== "linux") return;
  linuxTitlebarInitialized = true;

  const configureDragFlags = () => {
    if (window.wails && window.wails.flags) {
      window.wails.flags.deferDragToMouseMove = true;
      if (!window.wails.flags.borderThickness || window.wails.flags.borderThickness < 6) {
        window.wails.flags.borderThickness = 6;
      }
    }
  };
  configureDragFlags();
  setTimeout(configureDragFlags, 100);

  const syncMaxState = async () => {
    try {
      const wasMax = document.documentElement.classList.contains("is-win-maximized");
      const isMax = Boolean(await window.runtime?.WindowIsMaximised?.());
      document.documentElement.classList.toggle("is-win-maximized", isMax);
      const maxBtn = document.getElementById("linuxWinMaxBtn");
      if (maxBtn) {
        const lbl = isMax ? "还原" : "最大化";
        maxBtn.title = lbl;
        maxBtn.setAttribute("aria-label", lbl);
      }
      if (wasMax && !isMax) {
        const frame = document.getElementById("appFrame");
        if (frame) {
          // Force WebKitGTK software renderer to invalidate stale corner tiles after unmaximize.
          frame.style.transform = "translateZ(0)";
          requestAnimationFrame(() => {
            frame.style.transform = "";
          });
        }
      }
    } catch {
      // Ignore runtime unavailability.
    }
  };

  const titlebar = document.getElementById("linuxTitlebar");
  const minBtn = document.getElementById("linuxWinMinBtn");
  const maxBtn = document.getElementById("linuxWinMaxBtn");
  const closeBtn = document.getElementById("linuxWinCloseBtn");

  minBtn?.addEventListener("click", (e) => {
    e.stopPropagation();
    window.runtime?.WindowMinimise?.();
  });
  maxBtn?.addEventListener("click", (e) => {
    e.stopPropagation();
    window.runtime?.WindowToggleMaximise?.();
    setTimeout(syncMaxState, 60);
    setTimeout(syncMaxState, 180);
  });
  closeBtn?.addEventListener("click", (e) => {
    e.stopPropagation();
    window.runtime?.Quit?.();
  });
  titlebar?.addEventListener("dblclick", (e) => {
    if (e.target instanceof Element && e.target.closest(".linux-win-ctrls")) return;
    window.runtime?.WindowToggleMaximise?.();
    setTimeout(syncMaxState, 60);
    setTimeout(syncMaxState, 180);
  });

  window.addEventListener("resize", () => {
    void syncMaxState();
  });
  void syncMaxState();
}

document.addEventListener("DOMContentLoaded", bootstrap);


// ---------------- Bidirectional Full-Disk File Transfer ----------------

let fileAvailablePeers = [];
let fileSelectedPeerId = "";
let fileActiveTaskCount = 0;
let fileQueueExpanded = false;
let fileQueuePollTimer = null;
let fileSeenFinishedTasks = new Set();
let fileDragState = null; // { sourceSide: "local" | "remote", paths: string[] }
let filePromptResolver = null;
const fileIconCache = new Map(); // iconKey -> dataURL
const fileOpeningRemotePaths = new Set();

const filePaneState = {
  local: {
    initialized: false,
    roots: [],
    pathSep: "\\",
    homeDir: "",
    defaultDropDir: "",
    path: "",
    parentPath: "",
    entries: [],
    selected: new Set(),
    search: "",
    permissionDenied: false,
    permissionHint: "",
    loading: false,
    error: "",
  },
  remote: {
    initialized: false,
    peerId: "",
    roots: [],
    pathSep: "\\",
    homeDir: "",
    defaultDropDir: "",
    path: "",
    parentPath: "",
    entries: [],
    selected: new Set(),
    search: "",
    permissionDenied: false,
    permissionHint: "",
    unsupported: false,
    loading: false,
    error: "",
  },
};

function computeAvailableFilePeers() {
  const peers = [];
  for (const sess of getActiveSessions()) {
    if (sess?.active && sess.transportMode !== "DIRECT_TCP" && sess.profileId) {
      peers.push({
        peerId: `client:${sess.profileId}`,
        mode: "controlling",
        name: sess.profileName || "被控设备",
        shortFingerprint: sess.peerFingerprintShort || "",
        deviceType: "pc",
      });
    }
  }
  const sfPeer = currentClientSnap?.standaloneFilePeer;
  if (sfPeer?.peerId && !peers.some((p) => p.peerId === sfPeer.peerId)) {
    peers.push(sfPeer);
  }
  const hostPeers = currentSnapshot?.activeFilePeers;
  if (Array.isArray(hostPeers)) {
    for (const p of hostPeers) {
      if (p?.peerId) peers.push(p);
    }
  }
  return peers;
}

function syncFileTransferAvailability() {
  const nextPeers = computeAvailableFilePeers();
  const prevSig = JSON.stringify(fileAvailablePeers);
  const nextSig = JSON.stringify(nextPeers);
  fileAvailablePeers = nextPeers;

  const navBtn = document.getElementById("navFilesBtn");
  if (navBtn) {
    navBtn.classList.toggle("hidden", nextPeers.length === 0);
  }

  const sel = document.getElementById("filePeerSelect");
  if (sel && prevSig !== nextSig) {
    const keepId = nextPeers.some((p) => p.peerId === fileSelectedPeerId)
      ? fileSelectedPeerId
      : (nextPeers[0]?.peerId || "");
    sel.innerHTML = "";
    nextPeers.forEach((p) => {
      const opt = document.createElement("option");
      opt.value = p.peerId;
      const dirLabel = p.mode === "controlled" ? "控制本机" : "被控端";
      opt.textContent = `${p.name || p.shortFingerprint} (${dirLabel})`;
      sel.appendChild(opt);
    });
    fileSelectedPeerId = keepId;
    sel.value = keepId;
    updateRemotePeerHeader();
    if (isFilesTabActive() && keepId && filePaneState.remote.peerId !== keepId) {
      filePaneState.remote.initialized = false;
      void loadFilePane("remote", "", true);
    }
  } else {
    if (!nextPeers.some((p) => p.peerId === fileSelectedPeerId)) {
      fileSelectedPeerId = nextPeers[0]?.peerId || "";
      if (sel) sel.value = fileSelectedPeerId;
    }
    updateRemotePeerHeader();
  }

  if (nextPeers.length === 0) {
    filePaneState.remote.initialized = false;
    filePaneState.remote.peerId = "";
    filePaneState.remote.entries = [];
    if (isFilesTabActive()) {
      switchTab("remote");
    }
  }
}

function updateRemotePeerHeader() {
  const peer = fileAvailablePeers.find((p) => p.peerId === fileSelectedPeerId) || null;
  const titleEl = document.getElementById("fileRemoteTitle");
  const roleEl = document.getElementById("fileRemoteRoleTag");
  if (titleEl) {
    titleEl.textContent = peer ? (peer.name || "对端设备") : "对端设备";
  }
  if (roleEl) {
    roleEl.textContent = peer?.mode === "controlled" ? "当前控制端" : "当前被控端";
  }
}

async function onFilesTabActivated() {
  syncFileTransferAvailability();
  if (fileAvailablePeers.length === 0) {
    try {
      const peers = await appApi()?.GetFileTransferPeers?.();
      if (Array.isArray(peers) && peers.length > 0) {
        fileAvailablePeers = peers;
        fileSelectedPeerId = fileSelectedPeerId || peers[0].peerId;
      }
    } catch {
      // Ignore refresh failure.
    }
  }
  if (!filePaneState.local.initialized) {
    await loadFilePane("local", "", true);
  }
  if (fileSelectedPeerId && (!filePaneState.remote.initialized || filePaneState.remote.peerId !== fileSelectedPeerId)) {
    await loadFilePane("remote", "", true);
  }
  await refreshFileTransferQueue();
}

async function handleOpenFileTransferEvent(peerId) {
  await Promise.allSettled([refreshClientSnapshot(), refreshSnapshot(false)]);
  syncFileTransferAvailability();
  if (peerId && fileAvailablePeers.some((p) => p.peerId === peerId)) {
    fileSelectedPeerId = peerId;
    const sel = document.getElementById("filePeerSelect");
    if (sel) sel.value = peerId;
  }
  switchTab("files");
}

function showHiddenFilesEnabled() {
  return Boolean(document.getElementById("fileShowHiddenCheck")?.checked);
}

function selectedConflictPolicy() {
  return document.getElementById("fileConflictSelect")?.value || "rename";
}

function formatEntryTimeShort(ms) {
  if (!ms || ms <= 0) return "--";
  const d = new Date(ms);
  const pad = (n) => String(n).padStart(2, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function formatSpeedHuman(bps) {
  const n = Number(bps) || 0;
  if (n <= 0) return "";
  return `${formatBytesHuman(n)}/s`;
}

async function loadFilePane(side, requestedPath = "", loadRootsFirst = false) {
  const api = appApi();
  if (!api) return;
  const st = filePaneState[side];
  const isRemote = side === "remote";
  const peerId = fileSelectedPeerId;
  if (isRemote && !peerId) {
    st.entries = [];
    st.error = "暂无活跃的远控对端连接";
    renderFilePane(side);
    return;
  }

  st.loading = true;
  if (isRemote) {
    st.peerId = peerId;
    st.unsupported = false;
  }
  st.error = "";
  renderFilePane(side);

  try {
    let targetPath = requestedPath;
    if (loadRootsFirst || !st.initialized) {
      const roots = isRemote
        ? await api.ListRemoteFileRoots(peerId)
        : await api.ListLocalFileRoots();
      st.roots = Array.isArray(roots?.roots) ? roots.roots : [];
      st.pathSep = roots?.pathSep || (roots?.os === "windows" ? "\\" : "/");
      st.homeDir = roots?.homeDir || "";
      st.defaultDropDir = roots?.defaultDropDir || "";
      st.permissionDenied = Boolean(roots?.permissionDenied);
      st.permissionHint = roots?.permissionHint || "";
      st.initialized = true;
      if (!targetPath) {
        targetPath = st.defaultDropDir || st.homeDir || "";
      }
    }

    const listResp = isRemote
      ? await api.ListRemoteFiles(peerId, targetPath, showHiddenFilesEnabled())
      : await api.ListLocalFiles(targetPath, showHiddenFilesEnabled());

    st.path = listResp?.currentPath ?? targetPath;
    st.parentPath = listResp?.parentPath ?? "";
    st.pathSep = listResp?.pathSep || st.pathSep;
    st.entries = Array.isArray(listResp?.entries) ? listResp.entries : [];
    st.permissionDenied = Boolean(listResp?.permissionDenied);
    st.permissionHint = listResp?.permissionHint || st.permissionHint;
    st.selected.clear();
    updateRemoteStatusBanner();
  } catch (err) {
    const msg = String(err?.message || err || "加载目录失败");
    st.error = msg;
    if (isRemote && msg.includes("暂不支持文件传输")) {
      st.unsupported = true;
    }
    updateRemoteStatusBanner();
  } finally {
    st.loading = false;
    renderFilePane(side);
  }
}

function updateRemoteStatusBanner() {
  const banner = document.getElementById("fileStatusBanner");
  if (!banner) return;
  const rem = filePaneState.remote;
  let text = "";
  if (rem.unsupported) {
    text = "当前对端版本暂不支持文件传输，请升级对方 LDQ 远程端后重试。";
  } else if (rem.permissionDenied) {
    text = rem.permissionHint || "对端权限不足：请在对方设备上授予所有文件访问权限。";
  } else if (rem.error && !rem.loading) {
    text = `读取对端目录失败：${rem.error}`;
  }
  banner.textContent = text;
  banner.classList.toggle("hidden", !text);
}

function renderFileRoots(side) {
  const st = filePaneState[side];
  const container = document.getElementById(side === "local" ? "fileLocalRoots" : "fileRemoteRoots");
  if (!container) return;
  container.innerHTML = "";

  const overviewChip = document.createElement("button");
  overviewChip.type = "button";
  overviewChip.className = `file-root-chip${st.path === "" ? " selected" : ""}`;
  overviewChip.textContent = "全部磁盘";
  overviewChip.onclick = () => void loadFilePane(side, "", false);
  container.appendChild(overviewChip);

  (st.roots || []).forEach((r) => {
    const btn = document.createElement("button");
    btn.type = "button";
    const norm = (p) => String(p || "").replace(/[\\/]+$/, "").toLowerCase();
    const isSel = st.path !== "" && norm(st.path) === norm(r.path);
    btn.className = `file-root-chip${isSel ? " selected" : ""}`;
    btn.title = r.path;
    btn.textContent = r.name || r.path;
    btn.onclick = () => void loadFilePane(side, r.path, false);
    container.appendChild(btn);
  });
}

function renderFileBreadcrumb(side) {
  const st = filePaneState[side];
  const box = document.getElementById(side === "local" ? "fileLocalBreadcrumb" : "fileRemoteBreadcrumb");
  const upBtn = document.getElementById(side === "local" ? "fileLocalUpBtn" : "fileRemoteUpBtn");
  if (upBtn) {
    upBtn.disabled = st.path === "" && st.parentPath === "";
  }
  if (!box) return;
  box.innerHTML = "";

  const addCrumb = (label, targetPath) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "file-crumb-btn";
    b.textContent = label;
    b.onclick = () => void loadFilePane(side, targetPath, false);
    box.appendChild(b);
  };
  const addSep = () => {
    const s = document.createElement("span");
    s.className = "file-crumb-sep";
    s.textContent = "/";
    box.appendChild(s);
  };

  addCrumb("全部", "");
  if (!st.path) return;

  const sep = st.pathSep || "\\";
  if (sep === "/" && st.path.startsWith("/")) {
    const parts = st.path.split("/").filter(Boolean);
    let acc = "";
    parts.forEach((seg) => {
      addSep();
      acc += "/" + seg;
      addCrumb(seg, acc);
    });
    return;
  }

  const parts = st.path.split(/[\\/]+/).filter(Boolean);
  let acc = "";
  parts.forEach((seg, idx) => {
    addSep();
    if (idx === 0 && /^[A-Za-z]:$/.test(seg)) {
      acc = seg + "\\";
    } else {
      acc = acc.endsWith("\\") ? acc + seg : (acc ? acc + "\\" + seg : seg);
    }
    addCrumb(seg, acc);
  });
}

function renderFilePane(side) {
  const st = filePaneState[side];
  renderFileRoots(side);
  renderFileBreadcrumb(side);

  const listEl = document.getElementById(side === "local" ? "fileLocalList" : "fileRemoteList");
  const selAllEl = document.getElementById(side === "local" ? "fileLocalSelectAll" : "fileRemoteSelectAll");
  if (!listEl) return;
  listEl.innerHTML = "";

  const q = (st.search || "").trim().toLowerCase();
  const visible = st.entries.filter((e) => !q || String(e.name || "").toLowerCase().includes(q));

  if (selAllEl) {
    const selectable = visible.filter((e) => !e.isDrive);
    selAllEl.checked = selectable.length > 0 && selectable.every((e) => st.selected.has(e.path));
  }

  if (st.loading && st.entries.length === 0) {
    listEl.innerHTML = `<div class="file-empty-state">正在读取目录...</div>`;
    syncPaneActionButtons(side);
    return;
  }
  if (st.error && st.entries.length === 0) {
    listEl.innerHTML = `<div class="file-empty-state">${escapeHtmlSimple(st.error)}</div>`;
    syncPaneActionButtons(side);
    return;
  }
  if (st.permissionDenied && st.entries.length === 0) {
    listEl.innerHTML = `<div class="file-empty-state">${escapeHtmlSimple(st.permissionHint || "权限不足")}</div>`;
    syncPaneActionButtons(side);
    return;
  }
  if (visible.length === 0) {
    listEl.innerHTML = `<div class="file-empty-state">${q ? "没有匹配的文件或文件夹" : "此文件夹为空，可直接拖入文件上传"}</div>`;
    syncPaneActionButtons(side);
    return;
  }

  const missingIcons = new Map();
  visible.forEach((entry) => {
    const row = document.createElement("div");
    const isSel = st.selected.has(entry.path);
    row.className = `file-entry-row${isSel ? " selected" : ""}`;
    row.dataset.side = side;
    row.dataset.filePath = entry.path;
    row.dataset.isDir = entry.isDir ? "true" : "false";
    row.draggable = !entry.isDrive;

    const chkCell = document.createElement("div");
    chkCell.className = "file-col-chk";
    const chk = document.createElement("input");
    chk.type = "checkbox";
    chk.checked = isSel;
    chk.disabled = Boolean(entry.isDrive);
    chk.onclick = (ev) => {
      ev.stopPropagation();
      if (chk.checked) st.selected.add(entry.path);
      else st.selected.delete(entry.path);
      renderFilePane(side);
    };
    chkCell.appendChild(chk);

    const nameCell = document.createElement("div");
    nameCell.className = "file-entry-namecell";
    const icon = document.createElement("span");
    icon.className = "file-entry-icon";
    const iconKey = computeFileIconKey(side, entry);
    icon.dataset.iconKey = iconKey;
    const cachedUrl = fileIconCache.get(iconKey);
    if (cachedUrl) {
      const img = document.createElement("img");
      img.className = "file-entry-sysicon";
      img.alt = "";
      img.draggable = false;
      img.src = cachedUrl;
      icon.appendChild(img);
    } else {
      icon.innerHTML = buildFileEntrySvg(entry);
      if (!missingIcons.has(iconKey)) {
        missingIcons.set(iconKey, {
          key: iconKey,
          path: entry.path || entry.name || "",
          isDir: Boolean(entry.isDir),
          isDrive: Boolean(entry.isDrive),
          isLocal: side === "local",
        });
      }
    }
    const nameTxt = document.createElement("span");
    nameTxt.className = "file-entry-name";
    nameTxt.title = entry.path;
    nameTxt.textContent = entry.name;
    nameCell.appendChild(icon);
    nameCell.appendChild(nameTxt);

    const sizeCell = document.createElement("span");
    sizeCell.className = "file-entry-size mono-small";
    if (entry.isDrive && entry.totalBytes > 0) {
      sizeCell.textContent = `剩 ${formatBytesHuman(entry.freeBytes)}`;
    } else if (entry.isDir) {
      sizeCell.textContent = "--";
    } else {
      sizeCell.textContent = formatBytesHuman(entry.size);
    }

    const timeCell = document.createElement("span");
    timeCell.className = "file-entry-time mono-small";
    timeCell.textContent = entry.isDrive ? "" : formatEntryTimeShort(entry.modTimeMs);

    row.appendChild(chkCell);
    row.appendChild(nameCell);
    row.appendChild(sizeCell);
    row.appendChild(timeCell);

    row.onclick = (ev) => {
      if (entry.isDrive) {
        void loadFilePane(side, entry.path, false);
        return;
      }
      if (ev.ctrlKey || ev.metaKey) {
        if (st.selected.has(entry.path)) st.selected.delete(entry.path);
        else st.selected.add(entry.path);
      } else {
        st.selected.clear();
        st.selected.add(entry.path);
      }
      renderFilePane(side);
    };
    row.ondblclick = () => {
      if (entry.isDir || entry.isDrive) {
        void loadFilePane(side, entry.path, false);
        return;
      }
      if (side === "local") {
        void handleOpenLocalFile(entry);
      } else {
        void handleOpenRemoteFile(entry);
      }
    };

    row.addEventListener("dragstart", (ev) => {
      if (entry.isDrive) {
        ev.preventDefault();
        return;
      }
      const paths = st.selected.has(entry.path) ? [...st.selected] : [entry.path];
      fileDragState = { sourceSide: side, paths };
      try {
        ev.dataTransfer.effectAllowed = "copy";
        ev.dataTransfer.setData("text/plain", JSON.stringify(fileDragState));
      } catch {
        // Ignore drag data restrictions.
      }
    });
    row.addEventListener("dragend", () => {
      fileDragState = null;
      clearFileDropHighlights();
    });

    listEl.appendChild(row);
  });

  syncPaneActionButtons(side);
  if (missingIcons.size > 0) {
    void requestMissingFileIcons([...missingIcons.values()]);
  }
}

const perFileWindowsIconExts = new Set([".exe", ".lnk", ".ico", ".url", ".msi", ".scr", ".cur", ".ani", ".appref-ms"]);

function computeFileIconKey(side, entry) {
  const isLocal = side === "local";
  if (entry.isDrive) {
    return isLocal ? `drive:local:${String(entry.path || "").toLowerCase()}` : "drive:remote";
  }
  if (entry.isDir) {
    return isLocal ? `dir:local:${String(entry.path || "").toLowerCase()}` : "dir:generic";
  }
  const name = String(entry.name || entry.path || "");
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 ? name.slice(dot).toLowerCase() : "";
  if (isLocal && perFileWindowsIconExts.has(ext)) {
    return `path:local:${String(entry.path || "").toLowerCase()}`;
  }
  return `ext:${ext}`;
}

async function requestMissingFileIcons(items) {
  const api = appApi();
  if (!api?.GetFileIcons || !Array.isArray(items) || items.length === 0) return;
  const chunkSize = 120;
  for (let i = 0; i < items.length; i += chunkSize) {
    const chunk = items.slice(i, i + chunkSize);
    try {
      const result = await api.GetFileIcons(chunk);
      if (!result || typeof result !== "object") continue;
      let anyUpdated = false;
      for (const [k, url] of Object.entries(result)) {
        if (url) {
          fileIconCache.set(k, url);
          anyUpdated = true;
        }
      }
      if (anyUpdated) {
        document.querySelectorAll("#tab-files .file-entry-icon[data-icon-key]").forEach((el) => {
          const k = el.dataset.iconKey;
          const url = k ? (result[k] || fileIconCache.get(k)) : "";
          if (!url) return;
          const existingImg = el.querySelector("img.file-entry-sysicon");
          if (existingImg && existingImg.src === url) return;
          el.innerHTML = "";
          const img = document.createElement("img");
          img.className = "file-entry-sysicon";
          img.alt = "";
          img.draggable = false;
          img.src = url;
          el.appendChild(img);
        });
      }
    } catch {
      // Ignore icon lookup failure; fallback SVG stays visible.
    }
  }
}

async function handleOpenLocalFile(entry) {
  const api = appApi();
  if (!api?.OpenLocalFile || !entry?.path) return;
  try {
    await api.OpenLocalFile(entry.path);
  } catch (err) {
    showToast(`打开本地文件失败：${err?.message || err}`, true);
  }
}

async function handleOpenRemoteFile(entry) {
  const api = appApi();
  if (!api?.OpenRemoteFile || !entry?.path || !fileSelectedPeerId) return;
  if (fileOpeningRemotePaths.has(entry.path)) {
    showToast(`正在打开 ${entry.name}，请稍候...`);
    return;
  }
  const sizeBytes = Number(entry.size || 0);
  if (sizeBytes > 200 * 1024 * 1024) {
    const ok = await openFilePromptModal({
      title: "打开远程大文件",
      desc: `文件「${entry.name}」大小为 ${formatBytesHuman(sizeBytes)}，需要先下载到本地缓存目录后再打开，是否继续？`,
      showInput: false,
      confirmText: "下载并打开",
    });
    if (!ok) return;
  }

  fileOpeningRemotePaths.add(entry.path);
  showToast(`正在下载并打开 ${entry.name}...`);
  try {
    const res = await api.OpenRemoteFile(fileSelectedPeerId, entry.path);
    if (res?.autoSyncText) {
      showToast(`已打开 ${entry.name}（保存修改后将自动同步回对端）`);
    } else {
      showToast(`已打开 ${entry.name}`);
    }
  } catch (err) {
    showToast(`打开远程文件失败：${err?.message || err}`, true);
  } finally {
    fileOpeningRemotePaths.delete(entry.path);
    void refreshFileTransferQueue();
  }
}

function normPathCompare(p) {
  return String(p || "").replace(/[\\/]+$/, "").toLowerCase();
}

function handleRemoteFileSyncedEvent(ev) {
  if (!ev) return;
  if (ev.ok) {
    showToast(`远程文件已自动保存同步：${ev.fileName || "文件"}`);
    if (
      isFilesTabActive() &&
      ev.peerId === fileSelectedPeerId &&
      normPathCompare(filePaneState.remote.path) === normPathCompare(ev.remoteDir)
    ) {
      void loadFilePane("remote", filePaneState.remote.path, false);
    }
    void refreshFileTransferQueue();
  } else {
    showToast(`自动同步 ${ev.fileName || "远程文件"} 失败：${ev.error || "未知错误"}`, true);
  }
}

function buildFileEntrySvg(entry) {
  if (entry.isDrive) {
    return `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><rect x="1.75" y="4" width="12.5" height="8" rx="1.75" stroke="#60a5fa" stroke-width="1.3"/><circle cx="11.3" cy="8" r="0.95" fill="#60a5fa"/></svg>`;
  }
  if (entry.isDir) {
    return `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><path d="M1.75 3.6c0-.55.45-1 1-1h3.15c.3 0 .58.14.77.38l.83 1.02h5.75c.55 0 1 .45 1 1v6.9c0 .55-.45 1-1 1H2.75c-.55 0-1-.45-1-1V3.6z" fill="rgba(245,158,11,0.18)" stroke="#f59e0b" stroke-width="1.25" stroke-linejoin="round"/></svg>`;
  }
  const lower = String(entry.name || "").toLowerCase();
  const isMedia = /\.(png|jpe?g|gif|webp|bmp|svg|mp4|mkv|mov|avi|webm)$/.test(lower);
  const strokeColor = isMedia ? "#7dd3fc" : "#a1a1aa";
  return `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><path d="M3.5 1.8h5.6L12.5 5.2v9a1 1 0 0 1-1 1h-8a1 1 0 0 1-1-1V2.8a1 1 0 0 1 1-1z" stroke="${strokeColor}" stroke-width="1.25" stroke-linejoin="round"/><path d="M8.8 1.9v3.4h3.5" stroke="${strokeColor}" stroke-width="1.2" stroke-linejoin="round"/></svg>`;
}

function escapeHtmlSimple(s) {
  return String(s || "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
}

function syncPaneActionButtons(side) {
  const st = filePaneState[side];
  const selCount = st.selected.size;
  if (side === "local") {
    document.getElementById("fileLocalMkdirBtn").disabled = st.path === "";
    document.getElementById("fileLocalRenameBtn").disabled = selCount !== 1;
    document.getElementById("fileLocalDeleteBtn").disabled = selCount === 0;
    document.getElementById("fileUploadBtn").disabled = selCount === 0 || !fileSelectedPeerId;
  } else {
    document.getElementById("fileRemoteMkdirBtn").disabled = st.path === "" || !fileSelectedPeerId || st.unsupported;
    document.getElementById("fileRemoteRenameBtn").disabled = selCount !== 1 || !fileSelectedPeerId || st.unsupported;
    document.getElementById("fileRemoteDeleteBtn").disabled = selCount === 0 || !fileSelectedPeerId || st.unsupported;
    document.getElementById("fileDownloadBtn").disabled = selCount === 0 || !fileSelectedPeerId || st.unsupported;
  }
}

function openFilePromptModal({ title, desc = "", showInput = true, inputLabel = "名称", initialValue = "", danger = false, confirmText = "确定" }) {
  const modal = document.getElementById("filePromptModal");
  if (!modal) return Promise.resolve(null);
  document.getElementById("filePromptTitle").textContent = title;
  const descEl = document.getElementById("filePromptDesc");
  descEl.textContent = desc;
  descEl.classList.toggle("hidden", !desc);
  const fieldEl = document.getElementById("filePromptField");
  fieldEl.classList.toggle("hidden", !showInput);
  document.getElementById("filePromptLabel").textContent = inputLabel;
  const inp = document.getElementById("filePromptInput");
  inp.value = initialValue;
  const confirmBtn = document.getElementById("filePromptConfirmBtn");
  confirmBtn.textContent = danger ? "确认删除" : confirmText;
  confirmBtn.className = `btn ${danger ? "btn-danger-outline" : "btn-primary"}`;
  modal.classList.remove("hidden");
  if (showInput) {
    setTimeout(() => {
      inp.focus();
      inp.select();
    }, 20);
  }
  return new Promise((resolve) => {
    filePromptResolver = (accepted) => {
      modal.classList.add("hidden");
      filePromptResolver = null;
      if (!accepted) resolve(null);
      else resolve(showInput ? inp.value.trim() : true);
    };
  });
}

async function handleCreateFolder(side) {
  const st = filePaneState[side];
  if (!st.path) {
    showToast("请先进入具体目录后再新建文件夹", true);
    return;
  }
  const name = await openFilePromptModal({
    title: "新建文件夹",
    inputLabel: `在 ${st.path} 中新建文件夹`,
    initialValue: "新建文件夹",
  });
  if (!name) return;
  try {
    if (side === "local") {
      await appApi().CreateLocalFolder(st.path, name);
    } else {
      await appApi().CreateRemoteFolder(fileSelectedPeerId, st.path, name);
    }
    await loadFilePane(side, st.path, false);
    showToast(`已创建文件夹：${name}`);
  } catch (err) {
    showToast(`创建失败：${err?.message || err}`, true);
  }
}

async function handleRenameEntry(side) {
  const st = filePaneState[side];
  const paths = [...st.selected];
  if (paths.length !== 1) return;
  const entry = st.entries.find((e) => e.path === paths[0]);
  if (!entry || entry.isDrive) return;
  const nextName = await openFilePromptModal({
    title: "重命名",
    inputLabel: "输入新名称",
    initialValue: entry.name,
  });
  if (!nextName || nextName === entry.name) return;
  try {
    if (side === "local") {
      await appApi().RenameLocalFile(entry.path, nextName);
    } else {
      await appApi().RenameRemoteFile(fileSelectedPeerId, entry.path, nextName);
    }
    await loadFilePane(side, st.path, false);
    showToast(`已重命名为 ${nextName}`);
  } catch (err) {
    showToast(`重命名失败：${err?.message || err}`, true);
  }
}

async function handleDeleteEntries(side) {
  const st = filePaneState[side];
  const paths = [...st.selected];
  if (paths.length === 0) return;
  const confirmed = await openFilePromptModal({
    title: "确认删除",
    desc: `确定永久删除选中的 ${paths.length} 项（含文件夹内全部内容）吗？此操作不可撤销。`,
    showInput: false,
    danger: true,
  });
  if (!confirmed) return;
  try {
    const cnt = side === "local"
      ? await appApi().DeleteLocalFiles(paths)
      : await appApi().DeleteRemoteFiles(fileSelectedPeerId, paths);
    await loadFilePane(side, st.path, false);
    showToast(`已删除 ${cnt} 项`);
  } catch (err) {
    showToast(`删除失败：${err?.message || err}`, true);
  }
}

async function triggerFileUpload(localPaths, destDirOverride = "") {
  const api = appApi();
  if (!api || !fileSelectedPeerId || !Array.isArray(localPaths) || localPaths.length === 0) return;
  const destDir = destDirOverride || filePaneState.remote.path || filePaneState.remote.defaultDropDir || "";
  try {
    const task = await api.StartFileUpload(fileSelectedPeerId, localPaths, destDir, selectedConflictPolicy());
    fileQueueExpanded = true;
    showToast(`已加入上传队列：${task.displayName}`);
    await refreshFileTransferQueue();
  } catch (err) {
    showToast(`启动上传失败：${err?.message || err}`, true);
  }
}

async function triggerFileDownload(remotePaths, destDirOverride = "") {
  const api = appApi();
  if (!api || !fileSelectedPeerId || !Array.isArray(remotePaths) || remotePaths.length === 0) return;
  const destDir = destDirOverride || filePaneState.local.path || filePaneState.local.defaultDropDir || "";
  try {
    const task = await api.StartFileDownload(fileSelectedPeerId, remotePaths, destDir, selectedConflictPolicy());
    fileQueueExpanded = true;
    showToast(`已加入下载队列：${task.displayName}`);
    await refreshFileTransferQueue();
  } catch (err) {
    showToast(`启动下载失败：${err?.message || err}`, true);
  }
}

let fileListScrollRafId = 0;
let fileListScrollVelocity = 0;
let fileListScrollEl = null;
let fileListScrollSide = "";
let fileListDragClientX = 0;
let fileListDragClientY = 0;

function stopFileListAutoScroll() {
  fileListScrollVelocity = 0;
  fileListScrollEl = null;
  fileListScrollSide = "";
  if (fileListScrollRafId) {
    cancelAnimationFrame(fileListScrollRafId);
    fileListScrollRafId = 0;
  }
}

function stepFileListAutoScroll() {
  fileListScrollRafId = 0;
  if (!fileListScrollEl || fileListScrollVelocity === 0 || !isFilesTabActive()) {
    stopFileListAutoScroll();
    return;
  }
  const prevTop = fileListScrollEl.scrollTop;
  fileListScrollEl.scrollTop = prevTop + fileListScrollVelocity;
  if (fileListScrollEl.scrollTop !== prevTop) {
    const zoneId = fileListScrollSide === "local" ? "fileLocalDropZone" : "fileRemoteDropZone";
    const zone = document.getElementById(zoneId);
    const hitEl = document.elementFromPoint(fileListDragClientX, fileListDragClientY);
    if (zone && hitEl && zone.contains(hitEl)) {
      const row = window.LdqFileDropHover.syncZoneDropHover(zone, fileListScrollSide, hitEl, true);
      updateZoneDropHintOverlay(zone, fileListScrollSide, row);
    }
  }
  fileListScrollRafId = requestAnimationFrame(stepFileListAutoScroll);
}

function updateFileListAutoScroll(listEl, side, clientY) {
  if (!listEl || !isFilesTabActive() || listEl.scrollHeight <= listEl.clientHeight + 2) {
    stopFileListAutoScroll();
    return;
  }
  const rect = listEl.getBoundingClientRect();
  const edgePx = 42;
  let velocity = 0;
  const canUp = listEl.scrollTop > 0;
  const canDown = listEl.scrollTop + listEl.clientHeight < listEl.scrollHeight - 1;
  if (canUp && clientY >= rect.top - 8 && clientY <= rect.top + edgePx) {
    const ratio = 1 - Math.max(0, clientY - rect.top) / edgePx;
    velocity = -Math.max(3, Math.round(3 + ratio * 10));
  } else if (canDown && clientY >= rect.bottom - edgePx && clientY <= rect.bottom + 8) {
    const ratio = 1 - Math.max(0, rect.bottom - clientY) / edgePx;
    velocity = Math.max(3, Math.round(3 + ratio * 10));
  }
  fileListScrollEl = listEl;
  fileListScrollSide = side;
  fileListScrollVelocity = velocity;
  if (velocity !== 0 && !fileListScrollRafId) {
    fileListScrollRafId = requestAnimationFrame(stepFileListAutoScroll);
  } else if (velocity === 0 && fileListScrollRafId) {
    cancelAnimationFrame(fileListScrollRafId);
    fileListScrollRafId = 0;
  }
}

function updateZoneDropHintOverlay(zone, side, hoveredRow) {
  const overlay = zone?.querySelector?.(".file-drop-hint-overlay");
  if (!overlay) return;
  if (hoveredRow) {
    const folderName = hoveredRow.querySelector(".file-entry-name")?.textContent?.trim() || hoveredRow.dataset.filePath || "所选文件夹";
    overlay.textContent = side === "local"
      ? `松手下载到「${folderName}」`
      : `松手上传到「${folderName}」`;
    return;
  }
  overlay.textContent = side === "local"
    ? "松手下载到本机当前目录"
    : "松手上传到对端当前目录";
}

function clearFileDropHighlights() {
  stopFileListAutoScroll();
  ["fileLocalDropZone", "fileRemoteDropZone"].forEach((id) => {
    const zone = document.getElementById(id);
    if (!zone) return;
    window.LdqFileDropHover.syncZoneDropHover(zone, id === "fileLocalDropZone" ? "local" : "remote", null, false);
    zone.querySelectorAll(".wails-drop-target-active").forEach((el) => el.classList.remove("wails-drop-target-active"));
    zone.classList.remove("wails-drop-target-active");
    updateZoneDropHintOverlay(zone, id === "fileLocalDropZone" ? "local" : "remote", null);
  });
}

function resolveHoveredDropFolder(side, targetEl) {
  const row = window.LdqFileDropHover.resolveHoveredDropFolderRow(side, targetEl);
  return row ? (row.dataset.filePath || "") : "";
}

function updateFileTransferExternalDropHover(clientX, clientY, fallbackTarget = null) {
  if (!isFilesTabActive() || fileAvailablePeers.length === 0 || !fileSelectedPeerId || filePaneState.remote.unsupported) {
    clearFileDropHighlights();
    return;
  }
  const zone = document.getElementById("fileRemoteDropZone");
  if (!zone) return;
  fileListDragClientX = clientX;
  fileListDragClientY = clientY;
  const hitEl = document.elementFromPoint(clientX, clientY) || fallbackTarget;
  const el = window.LdqFileDropHover.toElement(hitEl);
  if (!el || !zone.contains(el)) {
    clearFileDropHighlights();
    return;
  }
  const hoveredRow = window.LdqFileDropHover.syncZoneDropHover(zone, "remote", el, true);
  updateZoneDropHintOverlay(zone, "remote", hoveredRow);
  updateFileListAutoScroll(document.getElementById("fileRemoteList"), "remote", clientY);
}

const quickSendUiByProfileId = new Map();
let quickSendPollTimer = null;
let quickDropHoveredProfileId = "";
let pendingDockOpenPaths = [];
let pendingDockOpenSource = "";
let clipboardPasteInFlight = false;
let lastClipboardPasteTriggerMs = 0;
let quickDragClientX = 0;
let quickDragClientY = 0;
let quickScrollRafId = 0;
let quickScrollVelocity = 0;
let sidebarDragHoverBtn = null;
let sidebarDragSwitchTimer = null;

function isExternalFileDragEvent(ev) {
  if (fileDragState) return false;
  const types = ev?.dataTransfer?.types;
  if (!types) return false;
  for (let i = 0; i < types.length; i++) {
    if (types[i] === "Files") return true;
  }
  return false;
}

function findProfileById(profileId) {
  const profiles = Array.isArray(currentClientSnap?.profiles) ? currentClientSnap.profiles : [];
  return profiles.find((p) => p?.id === profileId) || null;
}

function findActiveControlledFilePeerForProfile(profile, matchedAuth = null) {
  return window.LdqQuickSendPolicy.findActiveControlledFilePeerForProfile(
    profile,
    currentSnapshot?.activeFilePeers || [],
    currentSnapshot?.authorizedClients || [],
    matchedAuth
  );
}

function canProfileAcceptQuickDrop(profile, st, isActiveHost, isOffline, controlledFilePeer = null) {
  return window.LdqQuickSendPolicy.canProfileAcceptQuickDrop(
    profile,
    st,
    isActiveHost,
    isOffline,
    controlledFilePeer
  );
}

function setQuickDropHoveredProfile(profileId, blockReason = "") {
  const nextId = profileId || "";
  if (quickDropHoveredProfileId === nextId) {
    if (nextId) {
      document.querySelectorAll(`.device-card[data-profile-id="${CSS.escape(nextId)}"]`).forEach((card) => {
        const canDrop = card.dataset.canQuickDrop !== "0";
        card.classList.toggle("is-file-drop-hover", canDrop);
        card.classList.toggle("is-file-drop-blocked", !canDrop);
      });
    }
    return;
  }
  if (quickDropHoveredProfileId) {
    document.querySelectorAll(`.device-card[data-profile-id="${CSS.escape(quickDropHoveredProfileId)}"]`).forEach((card) => {
      card.classList.remove("is-file-drop-hover", "is-file-drop-blocked");
    });
  }
  quickDropHoveredProfileId = nextId;
  if (nextId) {
    document.querySelectorAll(`.device-card[data-profile-id="${CSS.escape(nextId)}"]`).forEach((card) => {
      const canDrop = card.dataset.canQuickDrop !== "0";
      card.classList.toggle("is-file-drop-hover", canDrop);
      card.classList.toggle("is-file-drop-blocked", !canDrop);
      const pill = card.querySelector(".device-drop-pill");
      if (pill && !canDrop && blockReason) {
        pill.textContent = blockReason;
      }
    });
  }
}

function stopQuickDropAutoScroll() {
  quickScrollVelocity = 0;
  if (quickScrollRafId) {
    cancelAnimationFrame(quickScrollRafId);
    quickScrollRafId = 0;
  }
  const scrollEl = document.querySelector("#tab-remote .remote-scroll");
  if (scrollEl) {
    scrollEl.classList.remove("drag-scroll-top", "drag-scroll-bottom");
  }
}

function clearSidebarDragHover() {
  if (sidebarDragSwitchTimer) {
    clearTimeout(sidebarDragSwitchTimer);
    sidebarDragSwitchTimer = null;
  }
  if (sidebarDragHoverBtn) {
    sidebarDragHoverBtn.classList.remove("drag-tab-hover");
    sidebarDragHoverBtn = null;
  }
}

function clearQuickDropHoverAndScroll() {
  setQuickDropHoveredProfile("");
  stopQuickDropAutoScroll();
  clearSidebarDragHover();
  clearFileDropHighlights();
  document.querySelectorAll(".device-card.wails-drop-target-active").forEach((el) => {
    el.classList.remove("wails-drop-target-active");
  });
}

function updateHoveredCardAtPoint(clientX, clientY) {
  if (!isRemoteTabActive()) {
    setQuickDropHoveredProfile("");
    return;
  }
  const el = document.elementFromPoint(clientX, clientY);
  const card = el?.closest?.("#remoteHostList .device-card[data-profile-id]");
  if (!card) {
    setQuickDropHoveredProfile("");
    return;
  }
  setQuickDropHoveredProfile(card.dataset.profileId || "", card.dataset.quickDropBlockReason || "");
}

function stepQuickDropAutoScroll() {
  quickScrollRafId = 0;
  if (!isRemoteTabActive() || quickScrollVelocity === 0) {
    stopQuickDropAutoScroll();
    return;
  }
  const scrollEl = document.querySelector("#tab-remote .remote-scroll");
  if (!scrollEl) {
    stopQuickDropAutoScroll();
    return;
  }
  const prevTop = scrollEl.scrollTop;
  scrollEl.scrollTop = prevTop + quickScrollVelocity;
  if (scrollEl.scrollTop !== prevTop) {
    updateHoveredCardAtPoint(quickDragClientX, quickDragClientY);
  }
  quickScrollRafId = requestAnimationFrame(stepQuickDropAutoScroll);
}

function updateQuickDropAutoScroll(clientY) {
  const scrollEl = document.querySelector("#tab-remote .remote-scroll");
  if (!scrollEl || !isRemoteTabActive() || scrollEl.scrollHeight <= scrollEl.clientHeight + 2) {
    stopQuickDropAutoScroll();
    return;
  }
  const rect = scrollEl.getBoundingClientRect();
  const edgePx = 58;
  let velocity = 0;
  const canScrollUp = scrollEl.scrollTop > 0;
  const canScrollDown = scrollEl.scrollTop + scrollEl.clientHeight < scrollEl.scrollHeight - 1;

  if (canScrollUp && clientY >= rect.top - 10 && clientY <= rect.top + edgePx) {
    const ratio = 1 - Math.max(0, clientY - rect.top) / edgePx;
    velocity = -Math.max(3, Math.round(3 + ratio * 12));
  } else if (canScrollDown && clientY >= rect.bottom - edgePx && clientY <= rect.bottom + 10) {
    const ratio = 1 - Math.max(0, rect.bottom - clientY) / edgePx;
    velocity = Math.max(3, Math.round(3 + ratio * 12));
  }

  scrollEl.classList.toggle("drag-scroll-top", velocity < 0);
  scrollEl.classList.toggle("drag-scroll-bottom", velocity > 0);
  quickScrollVelocity = velocity;
  if (velocity !== 0 && !quickScrollRafId) {
    quickScrollRafId = requestAnimationFrame(stepQuickDropAutoScroll);
  } else if (velocity === 0 && quickScrollRafId) {
    cancelAnimationFrame(quickScrollRafId);
    quickScrollRafId = 0;
  }
}

function scheduleQuickSendClear(profileId, delayMs) {
  const st = quickSendUiByProfileId.get(profileId);
  if (!st) return;
  if (st.clearTimer) clearTimeout(st.clearTimer);
  st.clearTimer = setTimeout(() => {
    const latest = quickSendUiByProfileId.get(profileId);
    if (latest && (latest.phase === "done" || latest.phase === "failed" || latest.phase === "canceled")) {
      quickSendUiByProfileId.delete(profileId);
      updateQuickSendCardsInDom(profileId);
    }
  }, delayMs);
}

function isQuickSendStateActive(st) {
  if (!st) return false;
  return (
    st.phase === "connecting" ||
    st.phase === "resolving" ||
    st.phase === "queued" ||
    st.phase === "scanning" ||
    st.phase === "running"
  );
}

function syncQuickSendCardVisual(row, profileId) {
  if (!row || !profileId) return;
  const isHovered = quickDropHoveredProfileId === profileId;
  const canDrop = row.dataset.canQuickDrop !== "0";
  const st = quickSendUiByProfileId.get(profileId);
  const hasPendingDock = pendingDockOpenPaths.length > 0 && !isHovered && !isQuickSendStateActive(st);
  row.classList.toggle("is-file-drop-hover", isHovered && canDrop);
  row.classList.toggle("is-file-drop-blocked", isHovered && !canDrop);
  row.classList.toggle("is-dock-pick-ready", hasPendingDock && canDrop);
  row.classList.toggle("is-dock-pick-blocked", hasPendingDock && !canDrop);

  const dropPill = row.querySelector(".device-drop-pill");
  if (dropPill) {
    if (isHovered) {
      dropPill.textContent = canDrop ? "松手发送至下载" : (row.dataset.quickDropBlockReason || "暂不可快速发送");
    } else if (hasPendingDock) {
      dropPill.textContent = canDrop ? "点击发送至下载" : (row.dataset.quickDropBlockReason || "暂不可快速发送");
    } else {
      dropPill.textContent = canDrop ? "松手发送至下载" : (row.dataset.quickDropBlockReason || "暂不可快速发送");
    }
  }

  const pill = row.querySelector(".device-quick-send-pill");
  const label = row.querySelector(".device-quick-send-label");
  const cancelBtn = row.querySelector(".device-quick-send-cancel");
  const fill = row.querySelector(".device-quick-send-fill");

  if (!st) {
    row.classList.remove("has-quick-send");
    if (pill) pill.className = "device-quick-send-pill";
    if (cancelBtn) cancelBtn.classList.add("hidden");
    if (fill) {
      fill.className = "device-quick-send-fill";
      fill.style.width = "0%";
    }
    return;
  }

  row.classList.add("has-quick-send");
  const total = Number(st.totalBytes || 0);
  const transferred = Number(st.transferredBytes || 0);
  const speed = Number(st.speedBytesPerSec || 0);
  const pct = total > 0 ? Math.min(100, Math.round((transferred / total) * 100)) : 0;

  let text = "准备发送...";
  let pillCls = "device-quick-send-pill";
  let fillCls = "device-quick-send-fill";
  let showCancel = false;
  let widthPct = "0%";

  if (st.phase === "connecting") {
    text = "正在连接...";
    fillCls += " is-indeterminate";
  } else if (st.phase === "resolving") {
    text = st.routeLabel ? `${st.routeLabel} · 准备目录...` : "定位下载目录...";
    fillCls += " is-indeterminate";
  } else if (st.phase === "queued" || st.phase === "scanning") {
    text = st.routeLabel ? `${st.routeLabel} · 排队中` : "排队准备...";
    fillCls += " is-indeterminate";
    showCancel = Boolean(st.taskId);
  } else if (st.phase === "running") {
    const spdStr = speed > 0 ? ` · ${formatBytesHuman(speed)}/s` : "";
    if (total > 0) {
      text = `${pct}%${spdStr}`;
      widthPct = `${Math.max(4, pct)}%`;
    } else {
      text = transferred > 0 ? `已传 ${formatBytesHuman(transferred)}${spdStr}` : "正在发送...";
      fillCls += " is-indeterminate";
    }
    showCancel = Boolean(st.taskId);
  } else if (st.phase === "done") {
    text = "✓ 已发送至下载";
    pillCls += " is-done";
    fillCls += " is-done";
    widthPct = "100%";
  } else if (st.phase === "canceled") {
    text = "已取消发送";
    pillCls += " is-failed";
    fillCls += " is-failed";
    widthPct = "100%";
  } else if (st.phase === "failed") {
    text = st.error ? `失败: ${st.error}` : "发送失败";
    pillCls += " is-failed";
    fillCls += " is-failed";
    widthPct = "100%";
  }

  if (pill) pill.className = pillCls;
  if (label) label.textContent = text;
  if (cancelBtn) cancelBtn.classList.toggle("hidden", !showCancel);
  if (fill) {
    fill.className = fillCls;
    fill.style.width = widthPct;
  }
}

function updateQuickSendCardsInDom(profileId) {
  document.querySelectorAll(`.device-card[data-profile-id="${CSS.escape(profileId)}"]`).forEach((row) => {
    syncQuickSendCardVisual(row, profileId);
  });
}

function syncAllQuickSendCardsInDom() {
  document.querySelectorAll("#remoteHostList .device-card[data-profile-id]").forEach((row) => {
    syncQuickSendCardVisual(row, row.dataset.profileId || "");
  });
}

function formatDockPendingBaseName(path) {
  const s = String(path || "").replace(/[\\/]+$/, "");
  const idx = Math.max(s.lastIndexOf("/"), s.lastIndexOf("\\"));
  return idx >= 0 ? s.slice(idx + 1) : s;
}

function isAnyBlockingModalOpen() {
  return Boolean(document.querySelector(".modal-backdrop:not(.hidden)"));
}

function isMacHostPlatform() {
  if (currentSnapshot?.hostOs === "darwin") return true;
  return /mac/i.test(navigator.platform || navigator.userAgent || "");
}

function isPasteShortcutTargetEditable(el) {
  if (!el || !(el instanceof Element)) return false;
  if (window.LdqEditMenu?.isTextControlElement?.(el)) return true;
  return Boolean(el.closest?.("input, textarea, [contenteditable='true'], [contenteditable='']"));
}

function shouldHandleGlobalClipboardPaste(ev) {
  if (ev?.defaultPrevented) return false;
  if (isAnyBlockingModalOpen()) return false;
  if (isPasteShortcutTargetEditable(ev?.target)) return false;
  if (isPasteShortcutTargetEditable(document.activeElement)) return false;
  return true;
}

async function tryEnterClipboardQuickSendMode() {
  const now = Date.now();
  if (clipboardPasteInFlight || (now - lastClipboardPasteTriggerMs) < 250) {
    return;
  }
  const reader = appApi()?.ReadClipboardFilesOrImage;
  if (!reader) return;
  clipboardPasteInFlight = true;
  lastClipboardPasteTriggerMs = now;
  try {
    const res = await reader();
    const paths = Array.isArray(res?.paths) ? res.paths : [];
    if (paths.length === 0) return;
    const source = res?.kind === "image" ? "clipboard-image" : "clipboard-files";
    setPendingDockOpenFiles(paths, source);
  } catch (err) {
    const msg = String(err?.message || err || "").trim();
    if (msg) showToast(`读取剪贴板失败: ${msg}`, true);
  } finally {
    clipboardPasteInFlight = false;
  }
}

function initGlobalClipboardQuickSendPaste() {
  if (document.body?.dataset.clipboardQuickSendWired === "1") return;
  if (document.body) document.body.dataset.clipboardQuickSendWired = "1";

  document.addEventListener("keydown", (ev) => {
    const key = String(ev.key || "").toLowerCase();
    if (key !== "v" || ev.altKey || ev.shiftKey) return;
    const isMac = isMacHostPlatform();
    const modOk = isMac ? (ev.metaKey && !ev.ctrlKey) : (ev.ctrlKey && !ev.metaKey);
    if (!modOk) return;
    if (!shouldHandleGlobalClipboardPaste(ev)) return;
    void tryEnterClipboardQuickSendMode();
  });

  document.addEventListener("paste", (ev) => {
    if (!shouldHandleGlobalClipboardPaste(ev)) return;
    void tryEnterClipboardQuickSendMode();
  });
}

function renderDockPendingFilesBanner() {
  const banner = document.getElementById("dockPendingFilesBanner");
  const titleEl = document.getElementById("dockPendingFilesTitle");
  const subEl = document.getElementById("dockPendingFilesSub");
  if (!banner) return;
  if (pendingDockOpenPaths.length === 0) {
    banner.classList.add("hidden");
    if (titleEl) titleEl.textContent = "";
    if (subEl) subEl.textContent = "";
    return;
  }
  const first = formatDockPendingBaseName(pendingDockOpenPaths[0]) || "文件";
  const count = pendingDockOpenPaths.length;
  if (titleEl) {
    if (pendingDockOpenSource === "clipboard-image") {
      titleEl.textContent = count > 1
        ? `已从剪贴板读取 ${count} 张待发送图片（${first} 等）`
        : `已从剪贴板读取待发送图片：${first}`;
    } else if (pendingDockOpenSource === "clipboard-files") {
      titleEl.textContent = count > 1
        ? `已从剪贴板读取 ${count} 个待发送文件（${first} 等）`
        : `已从剪贴板读取待发送文件：${first}`;
    } else {
      titleEl.textContent = count > 1 ? `已接收 ${count} 个待发送文件（${first} 等）` : `已接收待发送文件：${first}`;
    }
  }
  if (subEl) {
    subEl.textContent = "点击下方任意可用设备，即可直接发送到对方下载目录";
  }
  banner.classList.remove("hidden");
}

function setPendingDockOpenFiles(paths, source = "") {
  const next = Array.isArray(paths)
    ? paths.map((p) => String(p || "").trim()).filter(Boolean)
    : [];
  pendingDockOpenPaths = [...new Set(next)];
  pendingDockOpenSource = pendingDockOpenPaths.length > 0 ? String(source || "") : "";
  renderDockPendingFilesBanner();
  if (pendingDockOpenPaths.length > 0 && !isRemoteTabActive()) {
    switchTab("remote");
  }
  syncAllQuickSendCardsInDom();
}

function clearPendingDockOpenFiles() {
  if (pendingDockOpenPaths.length === 0) return;
  pendingDockOpenPaths = [];
  pendingDockOpenSource = "";
  renderDockPendingFilesBanner();
  syncAllQuickSendCardsInDom();
  try {
    appApi()?.ClearPendingDockOpenFiles?.();
  } catch {
    // Ignore cleanup error.
  }
}

function handleQuickSendEvent(ev) {
  const profileId = ev?.profileId;
  if (!profileId) return;
  const cur = quickSendUiByProfileId.get(profileId) || {};
  if (cur.clearTimer) {
    clearTimeout(cur.clearTimer);
    cur.clearTimer = null;
  }
  const task = ev?.task;
  if (ev?.phase === "task" && task) {
    const status = task.status || "queued";
    const next = {
      ...cur,
      phase: status,
      taskId: task.id || cur.taskId || "",
      peerId: task.peerId || cur.peerId || `quick:${profileId}`,
      routeLabel: ev.routeLabel || cur.routeLabel || "",
      destDir: ev.destDir || cur.destDir || "",
      transferredBytes: Number(task.transferredBytes || 0),
      totalBytes: Number(task.totalBytes || 0),
      speedBytesPerSec: Number(task.speedBytesPerSec || 0),
      error: task.error || "",
      clearTimer: null,
    };
    quickSendUiByProfileId.set(profileId, next);
    updateQuickSendCardsInDom(profileId);
    if (status === "done") {
      const prof = findProfileById(profileId);
      showToast(`已发送至「${prof?.name || "设备"}」下载目录`);
      scheduleQuickSendClear(profileId, 4500);
      void refreshFileTransferQueue();
    } else if (status === "failed" || status === "canceled") {
      if (status === "failed" && next.error) {
        showToast(`发送失败: ${next.error}`, true);
      }
      scheduleQuickSendClear(profileId, 5500);
      void refreshFileTransferQueue();
    } else {
      ensureQuickSendPollTimer();
    }
    return;
  }

  if (ev?.phase === "connecting" || ev?.phase === "resolving") {
    quickSendUiByProfileId.set(profileId, {
      ...cur,
      phase: ev.phase,
      routeLabel: ev.routeLabel || cur.routeLabel || "",
      error: "",
      clearTimer: null,
    });
    updateQuickSendCardsInDom(profileId);
  }
}

async function pollQuickSendTasks() {
  quickSendPollTimer = null;
  const activeEntries = [...quickSendUiByProfileId.entries()].filter(([, st]) => isQuickSendStateActive(st));
  if (activeEntries.length === 0) return;

  try {
    const tasks = (await appApi()?.ListFileTransfers?.()) || [];
    const byId = new Map();
    tasks.forEach((t) => {
      if (t?.id) byId.set(t.id, t);
    });

    activeEntries.forEach(([profileId, st]) => {
      if (!st.taskId) return;
      const t = byId.get(st.taskId);
      if (!t) return;
      const changed =
        t.status !== st.phase ||
        Number(t.transferredBytes || 0) !== Number(st.transferredBytes || 0) ||
        Number(t.totalBytes || 0) !== Number(st.totalBytes || 0) ||
        Number(t.speedBytesPerSec || 0) !== Number(st.speedBytesPerSec || 0);
      if (!changed) return;

      handleQuickSendEvent({
        profileId,
        phase: "task",
        routeLabel: st.routeLabel,
        destDir: st.destDir,
        task: t,
      });
    });
  } catch {
    // Ignore transient poll errors.
  }

  if ([...quickSendUiByProfileId.values()].some((st) => isQuickSendStateActive(st))) {
    quickSendPollTimer = setTimeout(() => { void pollQuickSendTasks(); }, 250);
  }
}

function ensureQuickSendPollTimer() {
  if (quickSendPollTimer) return;
  if ([...quickSendUiByProfileId.values()].some((st) => isQuickSendStateActive(st))) {
    quickSendPollTimer = setTimeout(() => { void pollQuickSendTasks(); }, 250);
  }
}

async function cancelQuickSendForProfile(profileId) {
  const st = quickSendUiByProfileId.get(profileId);
  if (!st?.taskId) return;
  try {
    await appApi()?.CancelFileTransfer?.(st.peerId || `quick:${profileId}`, st.taskId);
  } catch (err) {
    showToast(`取消发送失败: ${err?.message || err}`, true);
  }
}

async function triggerQuickSendDrop(profileId, paths) {
  if (!profileId || !Array.isArray(paths) || paths.length === 0) return;
  const prof = findProfileById(profileId);
  const card = document.querySelector(`.device-card[data-profile-id="${CSS.escape(profileId)}"]`);
  if (card && card.dataset.canQuickDrop === "0") {
    showToast(card.dataset.quickDropBlockReason || "当前设备不支持快速发送", true);
    return;
  }
  const prev = quickSendUiByProfileId.get(profileId);
  if (prev?.clearTimer) clearTimeout(prev.clearTimer);

  quickSendUiByProfileId.set(profileId, {
    phase: "connecting",
    taskId: "",
    peerId: `quick:${profileId}`,
    routeLabel: "",
    destDir: "",
    transferredBytes: 0,
    totalBytes: 0,
    speedBytesPerSec: 0,
    error: "",
    clearTimer: null,
  });
  updateQuickSendCardsInDom(profileId);

  try {
    const res = await appApi().QuickSendFilesToProfile(profileId, paths);
    if (res?.task) {
      handleQuickSendEvent({
        profileId,
        phase: "task",
        routeLabel: res.routeLabel || "",
        destDir: res.destDir || "",
        task: res.task,
      });
    }
    void refreshFileTransferQueue();
  } catch (err) {
    const msg = err?.message || String(err) || "快速发送失败";
    quickSendUiByProfileId.set(profileId, {
      phase: "failed",
      taskId: "",
      peerId: `quick:${profileId}`,
      routeLabel: "",
      destDir: "",
      transferredBytes: 0,
      totalBytes: 0,
      speedBytesPerSec: 0,
      error: msg,
      clearTimer: null,
    });
    updateQuickSendCardsInDom(profileId);
    showToast(`${prof?.name ? `${prof.name} ` : ""}${msg}`, true);
    scheduleQuickSendClear(profileId, 5500);
  }
}

async function handleWailsOSFileDrop(ev) {
  const rawPaths = Array.isArray(ev?.paths) ? ev.paths : [];
  const paths = rawPaths.map((p) => String(p || "").trim()).filter(Boolean);
  const preDropHoveredRowDir = document.querySelector('#fileRemoteList .file-entry-row[data-side="remote"].row-drop-target')?.dataset?.filePath || "";
  const x = Number(ev?.x || 0);
  const y = Number(ev?.y || 0);
  const dpr = window.devicePixelRatio || 1;
  const el = document.elementFromPoint(x, y) || (dpr > 1 ? document.elementFromPoint(x / dpr, y / dpr) : null);
  const hoveredDirAtDrop = resolveHoveredDropFolder("remote", el) || preDropHoveredRowDir;
  clearQuickDropHoverAndScroll();
  if (paths.length === 0) return;

  if (isRemoteTabActive()) {
    const card = el?.closest?.("#remoteHostList .device-card[data-profile-id]");
    if (card?.dataset?.profileId) {
      await triggerQuickSendDrop(card.dataset.profileId, paths);
      return;
    }
    showToast("请将文件拖到具体设备卡片上松手发送", false);
    return;
  }

  if (fileAvailablePeers.length === 0) {
    showToast("当前没有活跃的远控连接，无法上传文件", true);
    return;
  }
  if (!isFilesTabActive()) {
    switchTab("files");
  }
  let destDir = filePaneState.remote.path || filePaneState.remote.defaultDropDir || "";
  if (hoveredDirAtDrop) {
    destDir = hoveredDirAtDrop;
  }
  await triggerFileUpload(paths, destDir);
}

async function refreshFileTransferQueue() {
  const api = appApi();
  if (!api?.ListFileTransfers) return;
  try {
    const tasks = (await api.ListFileTransfers()) || [];
    let runningCount = 0;
    let totalSpeed = 0;
    let needRefreshRemote = false;
    let needRefreshLocal = false;

    tasks.forEach((t) => {
      if (t.status === "queued" || t.status === "running") {
        runningCount++;
        totalSpeed += Number(t.speedBytesPerSec || 0);
      } else if ((t.status === "done" || t.status === "failed") && !fileSeenFinishedTasks.has(t.id)) {
        fileSeenFinishedTasks.add(t.id);
        if (t.status === "done") {
          if (t.direction === "upload") needRefreshRemote = true;
          else needRefreshLocal = true;
        }
      }
    });

    fileActiveTaskCount = runningCount;
    const navBadge = document.getElementById("navFilesBadge");
    if (navBadge) {
      navBadge.classList.toggle("hidden", runningCount === 0);
      if (runningCount > 0) navBadge.textContent = String(runningCount);
    }

    renderFileTransferDock(tasks, runningCount, totalSpeed);
    if (isFilesTabActive()) {
      if (needRefreshRemote && fileSelectedPeerId) void loadFilePane("remote", filePaneState.remote.path, false);
      if (needRefreshLocal) void loadFilePane("local", filePaneState.local.path, false);
    }

    if (fileQueuePollTimer) {
      clearTimeout(fileQueuePollTimer);
      fileQueuePollTimer = null;
    }
    if (runningCount > 0 && isUiVisibleForPolling()) {
      fileQueuePollTimer = setTimeout(() => { void refreshFileTransferQueue(); }, 650);
    }
  } catch {
    // Ignore transient poll errors.
  }
}

function renderFileTransferDock(tasks, runningCount, totalSpeed) {
  const summaryEl = document.getElementById("fileQueueSummary");
  const speedEl = document.getElementById("fileQueueSpeed");
  const listEl = document.getElementById("fileTransferList");
  const toggleBtn = document.getElementById("fileToggleQueueBtn");
  if (summaryEl) {
    if (tasks.length === 0) {
      summaryEl.textContent = "暂无任务";
      summaryEl.className = "tag";
    } else if (runningCount > 0) {
      summaryEl.textContent = `${runningCount} 进行中 / 共 ${tasks.length}`;
      summaryEl.className = "tag tag-success";
    } else {
      summaryEl.textContent = `已完成 ${tasks.length} 项`;
      summaryEl.className = "tag";
    }
  }
  if (speedEl) {
    speedEl.textContent = runningCount > 0 && totalSpeed > 0 ? formatSpeedHuman(totalSpeed) : "";
  }
  if (toggleBtn) {
    toggleBtn.textContent = fileQueueExpanded ? "收起" : "展开";
  }
  if (!listEl) return;
  listEl.classList.toggle("hidden", !fileQueueExpanded || tasks.length === 0);
  listEl.innerHTML = "";

  tasks.forEach((t) => {
    const row = document.createElement("div");
    row.className = "file-task-row";
    const pct = t.totalBytes > 0
      ? Math.min(100, Math.round((Number(t.transferredBytes || 0) / Number(t.totalBytes)) * 100))
      : (t.status === "done" ? 100 : (t.totalFiles > 0 ? Math.min(100, Math.round((t.doneFiles / t.totalFiles) * 100)) : 0));

    const top = document.createElement("div");
    top.className = "file-task-top";

    const meta = document.createElement("div");
    meta.className = "file-task-meta";
    const dirTag = document.createElement("span");
    dirTag.className = `tag ${t.direction === "upload" ? "tag-success" : ""}`;
    const dirSvgPath = t.direction === "upload"
      ? "M47.104 453.632q0-43.008 20.992-57.856t66.048-14.848q20.48 0 64.512 0.512t93.696 0.512 96.768 0.512 74.752 0.512q38.912 1.024 61.44-6.656t22.528-35.328q0-20.48 1.536-48.64t1.536-48.64q1.024-35.84 20.48-45.568t49.152 14.848q30.72 24.576 71.68 58.368t84.992 69.12 86.016 69.632 74.752 59.904q29.696 24.576 30.208 46.592t-28.16 45.568q-29.696 24.576-70.144 56.32t-83.968 65.536-85.504 67.072-74.752 58.88q-35.84 28.672-58.88 21.504t-22.016-44.032l0-24.576 0-29.696q0-15.36-0.512-30.208t-0.512-27.136q0-25.6-15.36-32.256t-41.984-6.656q-29.696 0-77.824-0.512t-100.352-0.512-101.376-0.512-79.872-0.512q-13.312 0-27.648-2.56t-26.112-9.728-18.944-20.992-7.168-37.376q0-27.648-0.512-53.248t0.512-57.344z"
      : "M966.656 567.296q0 43.008-20.48 58.368t-65.536 15.36l-64.512 0q-44.032 0-93.696 0.512t-96.768 0.512l-74.752 0q-38.912 0-61.952 7.68t-22.016 35.328q0 20.48-1.024 48.64t-1.024 49.664q0 35.84-19.456 45.568t-50.176-13.824q-30.72-24.576-72.704-57.856t-85.504-68.096-86.016-68.608-75.264-59.392q-30.72-24.576-31.232-46.592t28.16-45.568q28.672-24.576 68.608-56.832t82.944-66.56 84.48-68.096 74.24-60.416q35.84-28.672 58.88-22.016t23.04 43.52l0 25.6q0 14.336 0.512 29.696t1.024 30.208 0.512 26.112q1.024 25.6 16.384 32.256t41.984 6.656q29.696 0 77.824-0.512t100.352-0.512 101.376-0.512 79.872-0.512q13.312 0 27.648 2.048t26.112 9.728 19.456 21.504 7.68 36.352q0 27.648 0.512 53.248t0.512 57.344z";
    const dirLabel = t.direction === "upload" ? "上传" : "下载";
    dirTag.innerHTML = `<svg class="file-tag-svg" viewBox="0 0 1024 1024" aria-hidden="true"><path fill="currentColor" d="${dirSvgPath}"></path></svg><span>${dirLabel}</span>`;
    const title = document.createElement("span");
    title.className = "file-task-title";
    title.textContent = t.displayName || "传输任务";
    title.title = `${t.displayName} → ${t.destDir}`;
    meta.appendChild(dirTag);
    meta.appendChild(title);

    const right = document.createElement("div");
    right.className = "btn-row";
    const detail = document.createElement("span");
    detail.className = "muted mono-small";
    if (t.status === "running") {
      const spd = formatSpeedHuman(t.speedBytesPerSec);
      detail.textContent = `${pct}% · ${formatBytesHuman(t.transferredBytes)}/${formatBytesHuman(t.totalBytes || t.transferredBytes)}${spd ? ` · ${spd}` : ""}`;
    } else if (t.status === "queued") {
      detail.textContent = "等待中";
    } else if (t.status === "done") {
      detail.textContent = t.skippedFiles > 0 ? `完成 (跳过 ${t.skippedFiles})` : "已完成";
    } else if (t.status === "canceled") {
      detail.textContent = "已取消";
    } else {
      detail.textContent = t.error ? `失败: ${t.error}` : "失败";
    }
    right.appendChild(detail);

    if (t.status === "queued" || t.status === "running") {
      const cBtn = document.createElement("button");
      cBtn.type = "button";
      cBtn.className = "btn btn-xs btn-ghost";
      cBtn.textContent = "取消";
      cBtn.onclick = async () => {
        await appApi()?.CancelFileTransfer?.(t.peerId || "", t.id);
        void refreshFileTransferQueue();
      };
      right.appendChild(cBtn);
    } else if (t.status === "failed" || t.status === "canceled") {
      const rBtn = document.createElement("button");
      rBtn.type = "button";
      rBtn.className = "btn btn-xs btn-outline";
      rBtn.textContent = "重试";
      rBtn.onclick = async () => {
        try {
          await appApi()?.RetryFileTransfer?.(t.peerId || "", t.id);
          void refreshFileTransferQueue();
        } catch (err) {
          showToast(`重试失败：${err?.message || err}`, true);
        }
      };
      right.appendChild(rBtn);
    }

    top.appendChild(meta);
    top.appendChild(right);

    const track = document.createElement("div");
    track.className = "file-task-prog-track";
    const fill = document.createElement("div");
    fill.className = `file-task-prog-fill${t.status === "done" ? " is-done" : t.status === "failed" ? " is-failed" : ""}`;
    fill.style.width = `${pct}%`;
    track.appendChild(fill);

    row.appendChild(top);
    row.appendChild(track);
    listEl.appendChild(row);
  });
}

function wirePaneDropZone(side) {
  const zone = document.getElementById(side === "local" ? "fileLocalDropZone" : "fileRemoteDropZone");
  if (!zone) return;

  zone.addEventListener("dragover", (ev) => {
    if (!fileDragState || fileDragState.sourceSide === side) return;
    ev.preventDefault();
    ev.dataTransfer.dropEffect = "copy";
    fileListDragClientX = ev.clientX;
    fileListDragClientY = ev.clientY;
    const hitEl = document.elementFromPoint(ev.clientX, ev.clientY) || ev.target;
    const row = window.LdqFileDropHover.syncZoneDropHover(zone, side, hitEl, true);
    updateZoneDropHintOverlay(zone, side, row);
    const listEl = document.getElementById(side === "local" ? "fileLocalList" : "fileRemoteList");
    updateFileListAutoScroll(listEl, side, ev.clientY);
  });

  zone.addEventListener("dragleave", (ev) => {
    if (!fileDragState || fileDragState.sourceSide === side) return;
    if (!ev.relatedTarget || !zone.contains(ev.relatedTarget)) {
      window.LdqFileDropHover.syncZoneDropHover(zone, side, null, false);
      updateZoneDropHintOverlay(zone, side, null);
      stopFileListAutoScroll();
    }
  });

  zone.addEventListener("drop", (ev) => {
    if (!fileDragState || fileDragState.sourceSide === side) return;
    ev.preventDefault();
    const hoveredDir = resolveHoveredDropFolder(side, ev.target);
    const draggedPaths = [...fileDragState.paths];
    const fromSide = fileDragState.sourceSide;
    fileDragState = null;
    clearFileDropHighlights();
    if (fromSide === "local" && side === "remote") {
      void triggerFileUpload(draggedPaths, hoveredDir);
    } else if (fromSide === "remote" && side === "local") {
      void triggerFileDownload(draggedPaths, hoveredDir);
    }
  });
}

function wireFileTransferEvents() {
  document.addEventListener("dragstart", (ev) => {
    const rawTarget = ev.target;
    const targetEl = rawTarget instanceof Element ? rawTarget : rawTarget?.parentElement;
    if (!targetEl) {
      ev.preventDefault();
      return;
    }
    if (targetEl.closest('.file-entry-row[draggable="true"]')) {
      return;
    }
    if (targetEl.closest("img, a, svg")) {
      ev.preventDefault();
      return;
    }
    if (targetEl.closest("input, textarea, [contenteditable='true']")) {
      return;
    }
    if (!targetEl.closest('[draggable="true"]')) {
      ev.preventDefault();
    }
  }, true);

  window.addEventListener("dragover", (ev) => {
    if (!fileDragState) {
      ev.preventDefault();
    }
    if (!isExternalFileDragEvent(ev)) return;
    ev.dataTransfer.dropEffect = "copy";
    quickDragClientX = ev.clientX;
    quickDragClientY = ev.clientY;

    const rawTarget = ev.target instanceof Element ? ev.target : ev.target?.parentElement;
    const navBtn = rawTarget?.closest?.('.nav-btn[data-tab="remote"], #navFilesBtn');
    if (navBtn && !navBtn.classList.contains("hidden")) {
      const targetTab = navBtn.dataset.tab;
      const canSwitchFiles = targetTab !== "files" || fileAvailablePeers.length > 0;
      if (canSwitchFiles) {
        if (sidebarDragHoverBtn !== navBtn) {
          clearSidebarDragHover();
          sidebarDragHoverBtn = navBtn;
          navBtn.classList.add("drag-tab-hover");
          if (
            (targetTab === "remote" && !isRemoteTabActive()) ||
            (targetTab === "files" && !isFilesTabActive())
          ) {
            sidebarDragSwitchTimer = setTimeout(() => {
              sidebarDragSwitchTimer = null;
              if (sidebarDragHoverBtn === navBtn) {
                switchTab(targetTab);
                clearSidebarDragHover();
              }
            }, 260);
          }
        }
        setQuickDropHoveredProfile("");
        stopQuickDropAutoScroll();
        return;
      }
    }
    clearSidebarDragHover();

    if (isRemoteTabActive()) {
      clearFileDropHighlights();
      updateHoveredCardAtPoint(ev.clientX, ev.clientY);
      updateQuickDropAutoScroll(ev.clientY);
    } else if (isFilesTabActive()) {
      setQuickDropHoveredProfile("");
      stopQuickDropAutoScroll();
      updateFileTransferExternalDropHover(ev.clientX, ev.clientY, rawTarget);
    } else {
      setQuickDropHoveredProfile("");
      stopQuickDropAutoScroll();
      clearFileDropHighlights();
    }
  });
  window.addEventListener("dragleave", (ev) => {
    if (!isExternalFileDragEvent(ev)) return;
    if (!ev.relatedTarget || !document.documentElement.contains(ev.relatedTarget)) {
      clearQuickDropHoverAndScroll();
    }
  });
  window.addEventListener("drop", (ev) => {
    const isExternal = isExternalFileDragEvent(ev);
    if (!fileDragState) {
      ev.preventDefault();
    }
    if (isExternal && window.runtime?.CanResolveFilePaths?.()) {
      const itemFiles = ev.dataTransfer?.items
        ? [...ev.dataTransfer.items].map((it) => (it.kind === "file" ? it.getAsFile() : null)).filter(Boolean)
        : [];
      const rawFiles = itemFiles.length > 0 ? itemFiles : [...(ev.dataTransfer?.files || [])].filter(Boolean);
      if (rawFiles.length > 0) {
        window.runtime.ResolveFilePaths(Math.round(ev.clientX || 0), Math.round(ev.clientY || 0), rawFiles);
      }
    }
    clearQuickDropHoverAndScroll();
  });
  window.addEventListener("blur", () => {
    clearQuickDropHoverAndScroll();
  });

  document.getElementById("filePeerSelect")?.addEventListener("change", (ev) => {
    fileSelectedPeerId = ev.target.value || "";
    updateRemotePeerHeader();
    filePaneState.remote.initialized = false;
    void loadFilePane("remote", "", true);
  });
  document.getElementById("fileShowHiddenCheck")?.addEventListener("change", () => {
    void loadFilePane("local", filePaneState.local.path, false);
    if (fileSelectedPeerId) void loadFilePane("remote", filePaneState.remote.path, false);
  });
  document.getElementById("fileRefreshAllBtn")?.addEventListener("click", async () => {
    fileIconCache.clear();
    try {
      await appApi()?.ClearFileIconCache?.();
    } catch {
      // Ignore cache clear failure.
    }
    void loadFilePane("local", filePaneState.local.path, true);
    if (fileSelectedPeerId) void loadFilePane("remote", filePaneState.remote.path, true);
    void refreshFileTransferQueue();
  });

  ["local", "remote"].forEach((side) => {
    const cap = side === "local" ? "Local" : "Remote";
    ["Roots", "Breadcrumb"].forEach((part) => {
      const strip = document.getElementById(`file${cap}${part}`);
      strip?.addEventListener("wheel", (ev) => {
        if (strip.scrollWidth <= strip.clientWidth) return;
        const delta = Math.abs(ev.deltaY) >= Math.abs(ev.deltaX) ? ev.deltaY : ev.deltaX;
        if (delta !== 0) {
          ev.preventDefault();
          strip.scrollLeft += delta;
        }
      }, { passive: false });
    });
    document.getElementById(`file${cap}UpBtn`)?.addEventListener("click", () => {
      void loadFilePane(side, filePaneState[side].parentPath, false);
    });
    document.getElementById(`file${cap}Search`)?.addEventListener("input", (ev) => {
      filePaneState[side].search = ev.target.value || "";
      renderFilePane(side);
    });
    document.getElementById(`file${cap}SelectAll`)?.addEventListener("change", (ev) => {
      const st = filePaneState[side];
      st.selected.clear();
      if (ev.target.checked) {
        const q = (st.search || "").trim().toLowerCase();
        st.entries.forEach((e) => {
          if (!e.isDrive && (!q || e.name.toLowerCase().includes(q))) {
            st.selected.add(e.path);
          }
        });
      }
      renderFilePane(side);
    });
    document.getElementById(`file${cap}MkdirBtn`)?.addEventListener("click", () => void handleCreateFolder(side));
    document.getElementById(`file${cap}RenameBtn`)?.addEventListener("click", () => void handleRenameEntry(side));
    document.getElementById(`file${cap}DeleteBtn`)?.addEventListener("click", () => void handleDeleteEntries(side));
    wirePaneDropZone(side);
  });

  document.getElementById("fileUploadBtn")?.addEventListener("click", () => {
    void triggerFileUpload([...filePaneState.local.selected]);
  });
  document.getElementById("fileDownloadBtn")?.addEventListener("click", () => {
    void triggerFileDownload([...filePaneState.remote.selected]);
  });

  document.getElementById("fileToggleQueueBtn")?.addEventListener("click", () => {
    fileQueueExpanded = !fileQueueExpanded;
    void refreshFileTransferQueue();
  });
  document.getElementById("fileClearTransfersBtn")?.addEventListener("click", async () => {
    await appApi()?.ClearFinishedFileTransfers?.();
    await refreshFileTransferQueue();
  });

  document.getElementById("filePromptCancelBtn")?.addEventListener("click", () => filePromptResolver?.(false));
  document.getElementById("filePromptConfirmBtn")?.addEventListener("click", () => filePromptResolver?.(true));
  document.getElementById("filePromptInput")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") filePromptResolver?.(true);
    else if (ev.key === "Escape") filePromptResolver?.(false);
  });
  bindModalBackdropDismiss("filePromptModal", () => filePromptResolver?.(false));
}

async function writePlainClipboardText(text) {
  if (appApi()?.CopyText) {
    await appApi().CopyText(text);
    return;
  }
  if (window.runtime?.ClipboardSetText) {
    await window.runtime.ClipboardSetText(text);
    return;
  }
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
  }
}

async function copyPlainText(text, successMsg) {
  if (!text) return;
  try {
    await writePlainClipboardText(text);
    if (successMsg) showToast(successMsg);
  } catch (err) {
    showToast(`复制失败：${err?.message || err}`, true);
  }
}

async function readPlainClipboardText() {
  try {
    if (appApi()?.GetClipboardText) {
      return String((await appApi().GetClipboardText()) || "");
    }
    if (window.runtime?.ClipboardGetText) {
      return String((await window.runtime.ClipboardGetText()) || "");
    }
    if (navigator.clipboard?.readText) {
      return String((await navigator.clipboard.readText()) || "");
    }
  } catch {
    // Ignore benign errors when clipboard is empty or holds non-text data.
  }
  return "";
}

function wireEditContextMenu() {
  const menuEl = document.getElementById("editContextMenu");
  const editApi = window.LdqEditMenu;
  if (!menuEl || !editApi || menuEl.dataset.wired === "1") return;
  menuEl.dataset.wired = "1";

  const SELECTABLE_CONTAINER_SELECTOR = ".fp-box, .log-box, .vdd-cmd-box, .pin-digits, .update-notes-box";
  let activeMenuCtx = null;

  function closeEditContextMenu() {
    activeMenuCtx = null;
    if (!menuEl.classList.contains("hidden")) {
      menuEl.classList.add("hidden");
      menuEl.replaceChildren();
    }
  }

  function isMacConsoleUI() {
    if (currentSnapshot?.hostOs === "darwin") return true;
    return /mac/i.test(navigator.platform || navigator.userAgent || "");
  }

  function readControlSelectionSnapshot(el) {
    const tag = String(el.tagName || "").toUpperCase();
    const isNativeControl = tag === "INPUT" || tag === "TEXTAREA";
    const value = isNativeControl ? String(el.value || "") : String(el.textContent || "");
    let selStart = null;
    let selEnd = null;
    let selectedText = "";
    if (isNativeControl) {
      try {
        if (typeof el.selectionStart === "number" && typeof el.selectionEnd === "number") {
          selStart = Math.max(0, Math.min(value.length, el.selectionStart));
          selEnd = Math.max(selStart, Math.min(value.length, el.selectionEnd));
          selectedText = value.slice(selStart, selEnd);
        }
      } catch {
        selStart = null;
        selEnd = null;
      }
    }
    if (selStart === null) {
      const selStr = window.getSelection()?.toString() || "";
      selectedText = selStr;
    }
    return {
      isNativeControl,
      value,
      selStart,
      selEnd,
      selectedText,
      editable: editApi.isEditableTextElement(el),
      password: editApi.isPasswordInputElement(el),
      hasSelection: selectedText.length > 0,
      hasValue: value.length > 0,
      maxLength: typeof el.maxLength === "number" ? el.maxLength : -1,
    };
  }

  function resolveEditMenuContext(ev) {
    const rawTarget = ev.target;
    const targetEl = rawTarget instanceof Element ? rawTarget : rawTarget?.parentElement;
    if (!targetEl) return null;

    const controlEl = targetEl.closest("input, textarea, [contenteditable='true'], [contenteditable='']");
    if (controlEl && editApi.isTextControlElement(controlEl)) {
      if (document.activeElement !== controlEl) {
        try {
          controlEl.focus({ preventScroll: true });
        } catch {
          controlEl.focus();
        }
      }
      const snap = readControlSelectionSnapshot(controlEl);
      return {
        kind: "control",
        targetEl: controlEl,
        ...snap,
      };
    }

    const containerEl = targetEl.closest(SELECTABLE_CONTAINER_SELECTOR);
    const winSel = window.getSelection();
    const selectedText = winSel ? winSel.toString() : "";
    let selectionMatchesTarget = false;
    if (selectedText.length > 0 && winSel && winSel.rangeCount > 0) {
      try {
        const range = winSel.getRangeAt(0);
        const common = range.commonAncestorContainer;
        const host = containerEl || targetEl;
        selectionMatchesTarget = host.contains(common) || Boolean(common?.contains?.(host)) || Boolean(winSel.containsNode?.(targetEl, true));
      } catch {
        selectionMatchesTarget = false;
      }
    }

    if (!containerEl && !selectionMatchesTarget) {
      return null;
    }

    const scopeEl = containerEl || targetEl;
    const scopeText = String(scopeEl.textContent || "");
    return {
      kind: "selection",
      targetEl: scopeEl,
      selectedText: selectionMatchesTarget ? selectedText : "",
      hasSelection: selectionMatchesTarget && selectedText.length > 0,
      hasValue: scopeText.trim().length > 0,
      canSelectContainer: Boolean(containerEl),
    };
  }

  function selectAllElementContents(el) {
    const sel = window.getSelection();
    if (!sel || !el) return;
    const range = document.createRange();
    range.selectNodeContents(el);
    sel.removeAllRanges();
    sel.addRange(range);
  }

  function restoreControlSelection(el, start, end) {
    if (!el || !el.isConnected) return false;
    try {
      el.focus({ preventScroll: true });
    } catch {
      el.focus();
    }
    if (typeof start === "number" && typeof end === "number") {
      try {
        el.setSelectionRange(start, end);
      } catch {
        // Inputs like number might reject setSelectionRange.
      }
    }
    return true;
  }

  function applyControlReplacement(el, start, end, insertedText, expectedValue, expectedCaret) {
    if (!restoreControlSelection(el, start, end)) return;

    if (typeof start === "number" && typeof end === "number") {
      let execWorked = false;
      try {
        if (insertedText === "") {
          execWorked = end > start ? Boolean(document.execCommand("delete")) : true;
        } else {
          execWorked = Boolean(document.execCommand("insertText", false, insertedText));
        }
      } catch {
        execWorked = false;
      }
      if (!execWorked || String(el.value || "") !== expectedValue) {
        try {
          if (typeof el.setRangeText === "function") {
            el.setRangeText(insertedText, start, end, "end");
          }
        } catch {
          // Fallback below handles controls without setRangeText support.
        }
        if (String(el.value || "") !== expectedValue) {
          el.value = expectedValue;
        }
        try {
          el.setSelectionRange(expectedCaret, expectedCaret);
        } catch {
          // Ignore setSelectionRange errors.
        }
        el.dispatchEvent(new Event("input", { bubbles: true }));
      }
      return;
    }

    // Fallback for contentEditable / controls without selectionStart.
    try {
      if (insertedText === "") {
        document.execCommand("delete");
      } else {
        document.execCommand("insertText", false, insertedText);
      }
    } catch {
      // Best-effort edit.
    }
  }

  async function executeMenuAction(actionId, ctx) {
    if (!ctx || !ctx.targetEl || !ctx.targetEl.isConnected) return;

    if (ctx.kind === "selection") {
      if (actionId === "copy") {
        const currentSel = window.getSelection()?.toString() || "";
        const toCopy = currentSel || ctx.selectedText;
        if (toCopy) await copyPlainText(toCopy, "");
      } else if (actionId === "selectAll") {
        selectAllElementContents(ctx.targetEl);
      }
      return;
    }

    const el = ctx.targetEl;
    if (!ctx.isNativeControl) {
      if (actionId === "selectAll") {
        el.focus({ preventScroll: true });
        selectAllElementContents(el);
      } else if (actionId === "copy") {
        const text = window.getSelection()?.toString() || ctx.selectedText;
        if (text) await copyPlainText(text, "");
      } else if (actionId === "cut") {
        const text = window.getSelection()?.toString() || ctx.selectedText;
        if (text) await copyPlainText(text, "");
        el.focus({ preventScroll: true });
        try { document.execCommand("delete"); } catch {}
      } else if (actionId === "paste") {
        const clip = await readPlainClipboardText();
        if (!clip) return;
        el.focus({ preventScroll: true });
        try { document.execCommand("insertText", false, clip); } catch {}
      } else if (actionId === "clear") {
        el.focus({ preventScroll: true });
        selectAllElementContents(el);
        try { document.execCommand("delete"); } catch {}
      }
      return;
    }

    if (actionId === "selectAll") {
      try {
        el.focus({ preventScroll: true });
      } catch {
        el.focus();
      }
      if (typeof el.select === "function") {
        el.select();
      }
      return;
    }

    if (actionId === "copy") {
      if (!ctx.password && ctx.selectedText) {
        await copyPlainText(ctx.selectedText, "");
      }
      restoreControlSelection(el, ctx.selStart, ctx.selEnd);
      return;
    }

    if (actionId === "cut") {
      if (!ctx.editable || ctx.password || !ctx.selectedText) return;
      await copyPlainText(ctx.selectedText, "");
      if (!el.isConnected) return;
      const curVal = String(el.value || "");
      const start = typeof ctx.selStart === "number" ? ctx.selStart : 0;
      const end = typeof ctx.selEnd === "number" ? ctx.selEnd : start;
      const expectedValue = curVal.slice(0, start) + curVal.slice(end);
      applyControlReplacement(el, start, end, "", expectedValue, start);
      return;
    }

    if (actionId === "paste") {
      if (!ctx.editable) return;
      const rawClip = await readPlainClipboardText();
      if (!rawClip || !el.isConnected) return;
      const singleLine = String(el.tagName || "").toUpperCase() === "INPUT";
      const curVal = String(el.value || "");
      const start = typeof ctx.selStart === "number" ? Math.min(curVal.length, ctx.selStart) : curVal.length;
      const end = typeof ctx.selEnd === "number" ? Math.max(start, Math.min(curVal.length, ctx.selEnd)) : start;
      const replacement = editApi.computePasteReplacement({
        value: curVal,
        selectionStart: start,
        selectionEnd: end,
        clipText: rawClip,
        maxLength: ctx.maxLength,
        singleLine,
      });
      if (!replacement.inserted && start === end) {
        restoreControlSelection(el, start, end);
        return;
      }
      applyControlReplacement(el, start, end, replacement.inserted, replacement.nextValue, replacement.nextCaret);
      return;
    }

    if (actionId === "clear") {
      if (!ctx.editable) return;
      const curVal = String(el.value || "");
      if (!curVal) {
        restoreControlSelection(el, 0, 0);
        return;
      }
      applyControlReplacement(el, 0, curVal.length, "", "", 0);
    }
  }

  function renderAndPositionMenu(ctx, clientX, clientY) {
    const items = editApi.buildEditMenuItems({
      kind: ctx.kind,
      editable: ctx.editable,
      password: ctx.password,
      hasSelection: ctx.hasSelection,
      hasValue: ctx.hasValue,
      canSelectContainer: ctx.canSelectContainer,
      isMac: isMacConsoleUI(),
    });
    if (!items.length) {
      closeEditContextMenu();
      return;
    }

    activeMenuCtx = ctx;
    menuEl.replaceChildren();
    items.forEach((item) => {
      if (item.type === "separator") {
        const sep = document.createElement("div");
        sep.className = "edit-context-sep";
        sep.setAttribute("role", "separator");
        menuEl.appendChild(sep);
        return;
      }
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "edit-context-item";
      btn.dataset.action = item.id;
      btn.setAttribute("role", "menuitem");
      btn.disabled = !item.enabled;

      const labelSpan = document.createElement("span");
      labelSpan.textContent = item.label;
      btn.appendChild(labelSpan);

      if (item.shortcut) {
        const scSpan = document.createElement("span");
        scSpan.className = "edit-context-shortcut";
        scSpan.textContent = item.shortcut;
        btn.appendChild(scSpan);
      }

      btn.addEventListener("click", (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        if (btn.disabled) return;
        const captured = activeMenuCtx;
        closeEditContextMenu();
        void executeMenuAction(item.id, captured);
      });
      menuEl.appendChild(btn);
    });

    menuEl.style.left = "-9999px";
    menuEl.style.top = "-9999px";
    menuEl.classList.remove("hidden");
    const rect = menuEl.getBoundingClientRect();
    const pos = editApi.computeEditMenuPosition({
      clientX,
      clientY,
      menuWidth: rect.width,
      menuHeight: rect.height,
      viewportWidth: window.innerWidth,
      viewportHeight: window.innerHeight,
    });
    menuEl.style.left = `${pos.left}px`;
    menuEl.style.top = `${pos.top}px`;
  }

  menuEl.addEventListener("mousedown", (ev) => {
    ev.preventDefault();
  });

  menuEl.addEventListener("contextmenu", (ev) => {
    ev.preventDefault();
    ev.stopPropagation();
  });

  document.addEventListener("contextmenu", (ev) => {
    const rawTarget = ev.target;
    const targetEl = rawTarget instanceof Element ? rawTarget : rawTarget?.parentElement;
    if (targetEl && targetEl.closest("#editContextMenu")) {
      ev.preventDefault();
      ev.stopPropagation();
      return;
    }

    const ctx = resolveEditMenuContext(ev);
    if (!ctx) {
      closeEditContextMenu();
      return;
    }

    ev.preventDefault();
    ev.stopPropagation();
    renderAndPositionMenu(ctx, ev.clientX, ev.clientY);
  }, true);

  document.addEventListener("mousedown", (ev) => {
    if (!activeMenuCtx) return;
    const targetEl = ev.target instanceof Element ? ev.target : ev.target?.parentElement;
    if (targetEl && targetEl.closest("#editContextMenu")) return;
    closeEditContextMenu();
  }, true);

  document.addEventListener("keydown", (ev) => {
    if (!activeMenuCtx) return;
    if (ev.key === "Escape") {
      ev.preventDefault();
      ev.stopPropagation();
      ev.stopImmediatePropagation?.();
      const target = activeMenuCtx.targetEl;
      const capturedKind = activeMenuCtx.kind;
      closeEditContextMenu();
      if (target && target.isConnected && capturedKind !== "selection") {
        try {
          target.focus({ preventScroll: true });
        } catch {
          // Ignore focus restore failure.
        }
      }
    }
  }, true);

  document.addEventListener("scroll", (ev) => {
    if (!activeMenuCtx) return;
    if (ev.target === menuEl || (ev.target instanceof Node && menuEl.contains(ev.target))) return;
    closeEditContextMenu();
  }, true);

  window.addEventListener("blur", closeEditContextMenu);
  window.addEventListener("resize", closeEditContextMenu);
}
