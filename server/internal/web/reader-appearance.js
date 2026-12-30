// Own all document-level reader settings, including the initial fullscreen delay.
import * as readerPrefs from './readerPrefs.js';
import { on, EVT } from './bus.js';

export function mountAppearance(els, onSettings) {
    const mediaDark = window.matchMedia('(prefers-color-scheme: dark)');
    let entryTimer;
    let immersive = false;
    // The settings dialog writes the shared state before emitting the event.
    // Keep the applied preferences here so mode changes remain detectable.
    let applied;

    function setImmersive(enabled) {
        clearTimeout(entryTimer);
        if (enabled === immersive) return;
        immersive = enabled;
        if (enabled) {
            document.body.dataset.readerImmersive = 'on';
            if (document.documentElement.requestFullscreen && !document.fullscreenElement) {
                document.documentElement.requestFullscreen().catch(() => {});
            }
        } else {
            delete document.body.dataset.readerImmersive;
            if (document.fullscreenElement && document.exitFullscreen) {
                document.exitFullscreen().catch(() => {});
            }
        }
    }

    function leaveImmersive() {
        if (!immersive) return;
        setImmersive(false);
        applied = readerPrefs.saveSettings({ immersiveMode: false });
        onSettings(applied, false);
    }

    function onKeyDown(e) {
        if (e.key === 'Escape') leaveImmersive();
    }

    function onFullscreenChange() {
        if (!document.fullscreenElement) leaveImmersive();
    }

    function reflect(s) {
        const root = document.documentElement;
        let themeKey = s.theme;
        let theme;
        if (themeKey === 'AUTO') {
            themeKey = mediaDark.matches ? 'NIGHT' : 'DAY';
            theme = readerPrefs.THEME_PRESETS[themeKey];
        } else if (themeKey === 'CUSTOM') {
            const fb = readerPrefs.THEME_PRESETS[
                mediaDark.matches ? 'NIGHT' : 'DAY'
            ];
            // 三色自定义；null 回退到系统深浅对应预设。chrome/border 从三色派生。
            theme = {
                bg: s.customBg || fb.bg,
                fg: s.customFg || fb.fg,
                chromeBg: s.customBg || fb.chromeBg,
                chromeFg: s.customFg || fb.chromeFg,
                muted: s.customMuted || fb.muted,
                border: s.customMuted || fb.border,
            };
        } else {
            theme = readerPrefs.THEME_PRESETS[themeKey];
        }
        const setVar = (k, v) => root.style.setProperty(k, v);
        setVar('--reader-bg', theme.bg);
        setVar('--reader-fg', theme.fg);
        setVar('--reader-chrome-bg', theme.chromeBg);
        setVar('--reader-chrome-fg', theme.chromeFg);
        setVar('--reader-muted', theme.muted);
        setVar('--reader-border', theme.border);
        setVar('--reader-font-size', s.fontSize + 'px');
        setVar('--reader-line-height', String(s.lineHeight));
        setVar('--reader-font-family', readerPrefs.FONT_FAMILIES[s.fontFamily] || readerPrefs.FONT_FAMILIES.SYSTEM);
        setVar('--reader-content-width', s.contentWidth + 'px');
        setVar('--reader-letter-spacing', s.letterSpacing + 'em');
        document.body.dataset.readerTheme = themeKey;
        if (els.autoscrollSpeedVal) els.autoscrollSpeedVal.textContent = s.autoScrollSpeed;
    }

    function apply(settings) {
        const previous = applied;
        applied = settings;
        reflect(settings);
        if (previous && (settings.firstLineIndent !== previous.firstLineIndent ||
            settings.paragraphSpacing !== previous.paragraphSpacing)) {
            const indent = settings.firstLineIndent ? 'indent-on' : 'indent-off';
            const gap = settings.paragraphSpacing ? 'gap-on' : 'gap-off';
            for (const p of els.content.querySelectorAll('.text-reader__p')) {
                const dropcap = p.classList.contains('text-reader__p--dropcap') ? ' text-reader__p--dropcap' : '';
                p.className = `text-reader__p ${indent} ${gap}${dropcap}`;
            }
        }
        const modeChanged = !previous || settings.readingMode !== previous.readingMode;
        if (modeChanged) {
            const display = settings.readingMode === 'scroll' ? 'none' : '';
            els.prev.style.display = display;
            els.next.style.display = display;
        }
        if (!previous && settings.immersiveMode) {
            entryTimer = setTimeout(() => setImmersive(true), 1500);
        } else if (previous && previous.immersiveMode !== settings.immersiveMode) {
            setImmersive(settings.immersiveMode);
        }
        onSettings(settings, modeChanged);
    }

    function onSchemeChange() {
        if (applied.theme === 'AUTO' || applied.theme === 'CUSTOM') reflect(applied);
    }

    apply(readerPrefs.getSettings());
    const unsubscribe = on(EVT.SETTINGS_CHANGED, ({ settings }) => apply(settings));
    mediaDark.addEventListener('change', onSchemeChange);
    document.addEventListener('fullscreenchange', onFullscreenChange);
    document.addEventListener('keydown', onKeyDown);

    return {
        dispose() {
            unsubscribe();
            mediaDark.removeEventListener('change', onSchemeChange);
            document.removeEventListener('fullscreenchange', onFullscreenChange);
            document.removeEventListener('keydown', onKeyDown);
            setImmersive(false);
            delete document.body.dataset.readerTheme;
        },
    };
}
