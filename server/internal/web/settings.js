// Settings feature module: extracted from app.js (loadConfig / renderSettings + 2 button listeners).
import { state } from './state.js';
import { showToast } from './toast.js';
import { apiRequest } from './api.js';
import { elements } from './dom.js';
import { escapeHtml } from './utils.js';

import * as readerPrefs from './readerPrefs.js';

function getFolderPaths() {
    return (state.folders || []).map(f => typeof f === 'string' ? f : (f.path || f.name || '')).filter(Boolean);
}

// GET and PUT both return ConfigPublic. Use the server's normalized roots,
// including configured paths that /folders omits while a drive is offline.
function applyConfig(data) {
    state.folders = data.scan.roots || [];
    state.videoExts = data.scan.video_extensions || [];
    state.imageExts = data.scan.image_extensions || [];
    state.textExts = data.scan.text_extensions || [];
    state.allowedRoots = data.system?.allowed_roots || [];
    state.enableDelete = !!data.system?.enable_delete;
    state.thumbMax = data.thumbnail?.max_size || 300;
    state.configLoaded = true;

    const paths = getFolderPaths();
    if (paths.length > 0) {
        // XSS-SAFE: paths escaped via escapeHtml()
        elements.infoScanRoots.innerHTML = `<div class="path-chip-group">${paths.map(p => `<span class="path-chip" title="${escapeHtml(p)}">${escapeHtml(p)}</span>`).join('')}</div>`;
    } else {
        elements.infoScanRoots.textContent = data.scan.auto_detect_roots ? '全盘自动检测' : '未指定扫描目录';
    }
}

let configRequest = 0;
let saving = false;

function updateEditorAvailability() {
    const disabled = !state.configLoaded || saving;
    if (elements.settingsRoots) elements.settingsRoots.disabled = disabled;
    if (elements.btnSaveSettings) elements.btnSaveSettings.disabled = disabled;
}

export async function loadConfig() {
    const request = ++configRequest;
    state.configLoaded = false;
    state.enableDelete = false;
    updateEditorAvailability();
    try {
        const data = await apiRequest(`${state.apiBase}/api/v1/admin/config`);
        if (request !== configRequest) return false;
        applyConfig(data);
        updateEditorAvailability();
        return true;
    } catch {
        if (request !== configRequest) return false;
        state.configLoaded = false;
        state.enableDelete = false;
        elements.infoScanRoots.textContent = '配置不可用';
        return false;
    }
}

// Render Settings View (Tab 4)
export function renderSettings() {
    renderThemeGrid();
    updateEditorAvailability();
    if (!state.configLoaded) {
        elements.settingsRoots.value = '';
        for (const el of [elements.settingsVideoExts, elements.settingsImageExts, elements.settingsTextExts,
            elements.settingsAllowedRoots, elements.settingsEnableDelete, elements.settingsThumbMax]) {
            el.textContent = '配置不可用';
        }
        elements.settingsEnableDelete.style.color = '';
        elements.settingsEnableDelete.style.fontWeight = '';
        return;
    }
    elements.settingsRoots.value = getFolderPaths().join('\n');
    elements.settingsVideoExts.textContent = state.videoExts.join(', ') || '未配置';
    elements.settingsImageExts.textContent = state.imageExts.join(', ') || '未配置';
    elements.settingsTextExts.textContent = state.textExts.join(', ') || '未配置';
    elements.settingsAllowedRoots.textContent = state.allowedRoots.join(', ') || '未配置（系统浏览已关闭，媒体访问仅限媒体库共享目录）';
    if (state.enableDelete) {
        elements.settingsEnableDelete.textContent = '⚠️ 已开启 (允许从客户端删除电脑媒体文件)';
        elements.settingsEnableDelete.style.color = 'var(--error)';
        elements.settingsEnableDelete.style.fontWeight = 'bold';
    } else {
        elements.settingsEnableDelete.textContent = '已禁用 (安全只读)';
        elements.settingsEnableDelete.style.color = '';
        elements.settingsEnableDelete.style.fontWeight = '';
    }
    elements.settingsThumbMax.textContent = `${state.thumbMax} px`;
}

function renderThemeGrid() {
    const grid = document.getElementById('settings-global-theme-grid');
    if (!grid) return;
    const currentTheme = readerPrefs.getSettings().theme || 'DAY';
    // XSS-SAFE: key/label come from the frozen THEME_LABELS constant — not user input
    grid.innerHTML = Object.entries(readerPrefs.THEME_LABELS).map(([key, label]) => {
        const isChecked = currentTheme === key ? 'checked' : '';
        return `
            <label class="reader-settings__theme-card">
                <input type="radio" name="globalTheme" value="${key}" ${isChecked}>
                <span class="reader-settings__theme-swatch" data-theme="${key}"></span>
                <span class="reader-settings__theme-label">${label}</span>
            </label>
        `;
    }).join('');
}

// Set up Settings-related event listeners (btnTriggerScan + btnSaveSettings).
// `elements` is the shared DOM element map from app.js.
export function setupSettingsListeners(elements) {
    const grid = document.getElementById('settings-global-theme-grid');
    if (grid) {
        grid.addEventListener('change', (e) => {
            if (e.target && e.target.name === 'globalTheme') {
                const newTheme = e.target.value;
                readerPrefs.saveSettings({ theme: newTheme });
                const label = readerPrefs.THEME_LABELS[newTheme] || newTheme;
                showToast(`🎨 应用全局主题已切换为：${label}`, 'success');
            }
        });
    }

    // Scan Trigger
    elements.btnTriggerScan.addEventListener('click', async () => {
        if (!state.configLoaded || elements.btnTriggerScan.disabled) return;
        elements.btnTriggerScan.disabled = true;
        try {
            await apiRequest(`${state.apiBase}/api/v1/admin/scan/trigger`, { method: 'POST' });
            showToast('已启动后台媒体扫描', 'success');
        } catch (e) {
            showToast(`扫描启动失败: ${e.message}`, 'error');
        } finally {
            elements.btnTriggerScan.disabled = !state.configLoaded;
        }
    });

    // Save Settings
    elements.btnSaveSettings.addEventListener('click', async () => {
        if (!state.configLoaded || saving) return;
        saving = true;
        const request = ++configRequest;
        updateEditorAvailability();
        const rootsText = elements.settingsRoots.value.trim();
        const roots = rootsText ? rootsText.split('\n').map(r => r.trim()).filter(r => r !== '') : [];

        try {
            const data = await apiRequest(`${state.apiBase}/api/v1/admin/config`, {
                method: 'PUT',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ roots })
            });
            if (request !== configRequest) return;
            applyConfig(data);
            renderSettings();
            showToast('已保存媒体库共享目录', 'success');
        } catch (e) {
            showToast(`配置保存失败: ${e.message}`, 'error');
        } finally {
            saving = false;
            updateEditorAvailability();
        }
    });
}
