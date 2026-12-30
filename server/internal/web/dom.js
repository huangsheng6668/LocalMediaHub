// Shared DOM element references. Module scripts are deferred, so the DOM is
// ready when this evaluates.
export const elements = {
    menuDashboard: document.getElementById('menu-dashboard'),
    menuBrowser: document.getElementById('menu-browser'),
    menuBookshelf: document.getElementById('menu-bookshelf'),
    menuBookmarks: document.getElementById('menu-bookmarks'),
    menuSettings: document.getElementById('menu-settings'),

    // Round 16 C1: Responsive sidebar drawer
    hamburgerBtn: document.getElementById('btn-hamburger'),
    sidebarBackdrop: document.getElementById('sidebar-backdrop'),
    sidebar: document.querySelector('.sidebar'),


    mainContent: document.querySelector('.main-content'),
    pageTitle: document.getElementById('page-title'),
    btnTriggerScan: document.getElementById('btn-trigger-scan'),
    btnThemeToggle: document.getElementById('btn-theme-toggle'),
    toastContainer: document.getElementById('toast-container'),

    // Views
    viewDashboard: document.getElementById('view-dashboard'),
    viewBrowser: document.getElementById('view-browser'),
    viewBookmarks: document.getElementById('view-bookmarks'),
    bookmarksManagerList: document.getElementById('bookmarks-manager-list'),
    viewSettings: document.getElementById('view-settings'),
    // Reader view (Task 15): hosts textReader render output and is reused as
    // the bookshelf container in Task 16 — single shared off-menu surface.
    viewReader: document.getElementById('view-reader'),

    // Stats
    statTexts: document.getElementById('stat-texts'),
    statVideos: document.getElementById('stat-videos'),
    statImages: document.getElementById('stat-images'),

    dashboardRecent: document.getElementById('dashboard-recent'),
    // Bookshelf dashboard embed host (Task 16). Stays empty when no
    // book_progress:* entries exist in localStorage.
    dashboardBookshelf: document.getElementById('dashboard-bookshelf'),
    dashboardStatus: document.getElementById('dashboard-status'),
    btnRefreshDashboard: document.getElementById('btn-refresh-dashboard'),
    btnCopyAddress: document.getElementById('btn-copy-address'),
    connectionNotice: document.getElementById('connection-notice'),
    connectionMessage: document.getElementById('connection-message'),
    btnReconnect: document.getElementById('btn-reconnect'),
    infoHost: document.getElementById('info-host'),
    infoScanRoots: document.getElementById('info-scan-roots'),
    // P4 (2026-09-03): transcode status rows in the 服务信息 dashboard card.
    infoTranscodeEncoder: document.getElementById('info-transcode-encoder'),
    infoTranscodeSessions: document.getElementById('info-transcode-sessions'),

    // Browser
    browserBreadcrumbs: document.getElementById('browser-breadcrumbs'),
    browserSortSelect: document.getElementById('browser-sort-select'),
    btnBrowserSortOrder: document.getElementById('btn-browser-sort-order'),
    sortOrderIcon: document.getElementById('sort-order-icon'),
    browserSearchInput: document.getElementById('browser-search-input'),
    btnBrowserSearch: document.getElementById('btn-browser-search'),
    browserList: document.getElementById('browser-list'),



    // Settings inputs
    settingsRoots: document.getElementById('settings-roots'),
    settingsVideoExts: document.getElementById('settings-video-exts'),
    settingsImageExts: document.getElementById('settings-image-exts'),
    settingsTextExts: document.getElementById('settings-text-exts'),
    settingsAllowedRoots: document.getElementById('settings-allowed-roots'),
    settingsEnableDelete: document.getElementById('settings-enable-delete'),
    settingsThumbMax: document.getElementById('settings-thumb-max'),
    btnSaveSettings: document.getElementById('btn-save-settings'),

    // Modals
    modalVideoPlayer: document.getElementById('modal-video-player'),
    videoPlayer: document.getElementById('html5-video-player'),
    videoModalTitle: document.getElementById('video-modal-title'),
    btnVideoDelete: document.getElementById('btn-video-delete'),
    btnCloseVideoModal: document.getElementById('btn-close-video-modal'),

    videoStatusOverlay: document.getElementById('video-status-overlay'),
    btnVideoRetry: document.getElementById('btn-video-retry'),
    videoStatusLabel: document.getElementById('video-status-label'),

    // Custom controls
    videoControlsOverlay: document.getElementById('video-controls-overlay'),
    videoSeekPreview: document.getElementById('video-seek-preview'),
    btnVideoBack: document.getElementById('btn-video-back'),
    btnVideoForward: document.getElementById('btn-video-forward'),
    videoProgress: document.getElementById('video-progress'),
    btnVideoPlayPause: document.getElementById('btn-video-play-pause'),
    videoTimeDisplay: document.getElementById('video-time-display'),
    btnVideoMute: document.getElementById('btn-video-mute'),
    videoVolume: document.getElementById('video-volume'),
    btnVideoFullscreen: document.getElementById('btn-video-fullscreen'),
    btnVideoSource: document.getElementById('btn-video-source'),
    btnVideoSpeed: document.getElementById('btn-video-speed'),
    videoSpeedMenu: document.getElementById('video-speed-menu'),

    modalImagePreview: document.getElementById('modal-image-preview'),
    lightboxPosition: document.getElementById('lightbox-position'),
    lightboxState: document.getElementById('lightbox-state'),
    btnImageRetry: document.getElementById('btn-image-retry'),
    lightboxZoom: document.getElementById('lightbox-zoom'),
    lightboxImg: document.getElementById('lightbox-img'),
    lightboxCaption: document.getElementById('lightbox-caption'),
    btnImagePrev: document.getElementById('btn-image-prev'),
    btnImageNext: document.getElementById('btn-image-next'),
    btnCloseImageModal: document.getElementById('btn-close-image-modal'),
    btnImageModeToggle: document.getElementById('btn-image-mode-toggle'),
    lightboxSingleView: document.getElementById('lightbox-single-view'),
    lightboxStitchView: document.getElementById('lightbox-stitch-view'),



    // Auth modal (Round 28 Task 12)
    authModal: document.getElementById('auth-modal'),
    authTokenInput: document.getElementById('auth-token-input'),
    authSaveBtn: document.getElementById('auth-save-btn'),
    authCancelBtn: document.getElementById('auth-cancel-btn')
};
