import { state } from './state.js';
import { apiRequest } from './api.js';
import { showToast } from './toast.js';

// The caller owns navigation and any open modal. Only a confirmed server
// response can trigger its completion callback.
async function deleteEntry(entry, recursive, onDeleted) {
    if (!state.enableDelete || !entry?.path) {
        showToast('无法删除，请检查服务端配置或文件路径', 'error');
        return;
    }
    if (entry.is_root) {
        showToast('无法删除根共享目录', 'error');
        return;
    }
    const warning = recursive
        ? '确定要彻底删除该文件夹及其中所有内容吗？\n此操作将递归删除文件夹下所有文件，且不可逆！\n\n文件夹：'
        : '确定要彻底删除该媒体文件吗？\n此操作不可逆！\n\n文件：';
    if (!confirm('⚠️ 警告：' + warning + entry.name)) return;

    const { path } = entry;
    try {
        await apiRequest(state.apiBase + '/api/v1/system/delete', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path, recursive }),
        });
    } catch (e) {
        showToast('删除失败：' + e.message, 'error');
        return;
    }
    showToast(recursive ? '文件夹删除成功' : '文件删除成功', 'success');
    onDeleted?.(path, recursive);
}

export function deleteMediaFile(file, onDeleted) {
    return deleteEntry(file, false, onDeleted);
}

export function deleteFolder(folder, onDeleted) {
    return deleteEntry(folder, true, onDeleted);
}
