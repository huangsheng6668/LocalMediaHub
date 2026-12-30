import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';

test('embedded SPA modules have no static import cycles or missing dependencies', () => {
    // Parse without executing browser code. Only the subprocess needs VM
    // modules, so the normal node --test command stays unchanged.
    const graph = JSON.parse(execFileSync(process.execPath, [
        '--experimental-vm-modules', '--no-warnings', '--input-type=module', '-e', `
            import { readdirSync, readFileSync } from 'node:fs';
            import { SourceTextModule } from 'node:vm';
            const graph = {};
            for (const file of readdirSync('.').filter(f => f.endsWith('.js'))) {
                const mod = new SourceTextModule(readFileSync(file, 'utf8'), { identifier: file });
                graph['./' + file] = mod.dependencySpecifiers;
            }
            console.log(JSON.stringify(graph));
        `,
    ], { cwd: new URL('.', import.meta.url), encoding: 'utf8' }));
    const done = new Set();
    function visit(name, chain = []) {
        if (done.has(name)) return;
        const route = [...chain, name];
        assert.ok(graph[name], 'missing embedded module ' + route.join(' → '));
        assert.ok(!chain.includes(name), 'cycle ' + route.join(' → '));
        for (const dep of graph[name]) visit(dep, route);
        done.add(name);
    }
    for (const file of Object.keys(graph)) visit(file);
    for (const dep of graph['./delete.js']) {
        assert.ok(['./api.js', './state.js', './toast.js'].includes(dep), 'view dependency ' + dep);
    }
});
