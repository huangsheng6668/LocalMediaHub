import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { setupJsdom, teardownJsdom } from './_snapshot-helpers.mjs';
import { state } from './state.js';
import { deleteMediaFile, deleteFolder } from './delete.js';

setupJsdom();
after(() => { delete global.confirm; teardownJsdom(); });

test('only confirmed successful deletes notify the view, with the original path and correct scope', async t => {
    const payloads = [];
    const completed = [];
    const notify = path => completed.push(path);
    const file = { name: 'a', path: '/media/a' };
    let status = 200;
    t.mock.method(global, 'fetch', async (url, init) => {
        assert.ok(url.endsWith('/system/delete'));
        payloads.push(JSON.parse(init.body));
        return Response.json({}, { status });
    });
    global.confirm = () => true;
    state.enableDelete = false;
    await deleteMediaFile(file, notify);
    state.enableDelete = true;
    await deleteFolder({ ...file, is_root: true }, notify);
    global.confirm = () => false;
    await deleteFolder(file, notify);
    assert.deepEqual(payloads, []);
    global.confirm = () => true;
    status = 403;
    await deleteMediaFile(file, notify);
    assert.deepEqual(completed, []);
    status = 200;
    const pending = deleteMediaFile(file, notify);
    file.path = '/media/other';
    await pending;
    await deleteFolder(file, notify);
    assert.deepEqual(completed, ['/media/a', '/media/other']);
    assert.deepEqual(payloads.slice(1), [
        { path: '/media/a', recursive: false },
        { path: '/media/other', recursive: true },
    ]);
});
