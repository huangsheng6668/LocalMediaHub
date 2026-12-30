#!/usr/bin/env bash
# Create separate, disposable source trees. Never edit production manifests.
set -euo pipefail
cd "$(dirname "$0")/../../.."
root=$PWD
case "${LMH_COMPARE:-r5-r6}" in
    r5-r6) out="$root/.cache/r6"; baseline=ceae000; candidate=5cc492a ;;
    r6-followup) out="$root/.cache/r6b"; baseline=5cc492a; candidate=433a163 ;;
    r6-recovery) out="$root/.cache/r6c"; baseline=4414eb0; candidate=81dddaf ;;
    r6-tail) out="$root/.cache/r6g"; baseline=b0a979f; candidate=67a3c76 ;;
    r6-early) out="$root/.cache/r6f"; baseline=525e786; candidate=b0a979f ;;
    r6-budget) out="$root/.cache/r6e"; baseline=d1db72f; candidate=525e786 ;;
    r6-reuse) out="$root/.cache/r6d"; baseline=744db5c; candidate=d1db72f ;;
    *) echo 'Unknown LMH_COMPARE' >&2; exit 2 ;;
esac
variant=${1:-}
case "$variant" in
    before) rev=$baseline ;;
    after) rev=${2:-$candidate} ;;
    *) echo 'usage: bash tools/perf/device/build.sh before|after [revision]' >&2; exit 2 ;;
esac
mkdir -p "$out"
dest=$(mktemp -d "$out/device-$variant.XXXXXXXX")
echo "Building $variant from $(git rev-parse "$rev") in $dest"
git archive "$rev" android docs/sbom | tar -x -C "$dest"
cd "$dest/android"
cp "$root/tools/perf/device/BenchActivity.kt" app/src/main/java/com/juziss/localmediahub/
python3 - "$variant" "${LMH_COMPARE:-r5-r6}" <<'PY'
from pathlib import Path
import sys
def patch(file, old, new):
    path = Path(file)
    text = path.read_text()
    assert text.count(old) == 1, (file,old)
    path.write_text(text.replace(old,new))
pkg = 'com.juziss.localmediahub.measure.'+sys.argv[1]
patch('app/build.gradle.kts','applicationId = "com.juziss.localmediahub"',f'applicationId = "{pkg}"')
manifest = 'app/src/main/AndroidManifest.xml'
patch(manifest, 'com.juziss.localmediahub.video',pkg+'.video')
patch(manifest, 'android:name=".MainActivity"', 'android:name=".BenchActivity"')
patch('app/src/main/res/values/strings.xml','name="app_name">LocalMediaHub<', 'name="app_name">LMH Test '+sys.argv[1]+'<')
patch('app/src/main/java/com/juziss/localmediahub/ui/screen/VideoPlayerScreen.kt', '                prepare()\n', '                com.juziss.localmediahub.BenchProbe.install(context, this)\n                prepare()\n')
if sys.argv[2] in ('r6-recovery', 'r6-reuse', 'r6-budget', 'r6-early', 'r6-tail'):
    base = 'app/src/main/java/com/juziss/localmediahub/'
    probe = 'com.juziss.localmediahub.BenchProbe'
    patch(base+'BenchActivity.kt', 'const val recovery = false', 'const val recovery = true')
    patch(base+'ui/screen/BufferingIndicator.kt', 'if (!visible) return@drawBehind',
          f'{probe}.badge(visible)\n                if (!visible) return@drawBehind')
    source = base+'ui/screen/SeekRangeDataSource.kt'
    patch(source, 'private var fetching = false', """private var fetching = false
    private var openedAt = 0L
    private var firstByte = 0L
    private var upstreamByte = -1L""")
    patch(source, 'val version = mediaVersion()', """openedAt = SystemClock.elapsedRealtime()
        firstByte = dataSpec.position
        upstreamByte = -1L
        val version = mediaVersion()""")
    patch(source, 'fetching = true', 'upstreamByte = spec.position\n        fetching = true')
    patch(source, 'override fun close() {', 'override fun close() {\n' +
          f'        if (active != null) {probe}.closed(openedAt, firstByte, upstreamByte, position)')
    if sys.argv[2] in ('r6-reuse', 'r6-budget', 'r6-early', 'r6-tail'):
        patch(base+'BenchActivity.kt', 'const val diagnostics = false', 'const val diagnostics = true')
        patch(source, 'val hit = recent.lastOrNull', f'{probe}.range(position, recent.size, 0)\n            val hit = recent.lastOrNull')
        patch(source, 'upstream.close()', f'{probe}.range(position, recent.size, -3)\n' +
              f'            try {{ upstream.close() }} finally {{ {probe}.range(position, recent.size, -4) }}')
        patch(source, 'catch (failure: IOException) {', """catch (failure: IOException) {
            val signal = when {
                failure is HttpDataSource.InvalidResponseCodeException -> failure.responseCode
                failure.javaClass == InterruptedIOException::class.java ||
                    failure.cause?.javaClass == InterruptedIOException::class.java -> -1
                else -> -2
            }
            """ + probe + ".range(spec.position, recent.size, signal)")
    if sys.argv[2] == 'r6-tail':
        control = base+'ui/screen/SeekLoadControl.kt'
        check = 'if (super.shouldStartPlayback(parameters))'
        patch(control, check, 'window?.let { ' + probe +
              '.startCheck(it.targetMs, parameters.playbackPositionUs, parameters.bufferedDurationUs) }\n        ' + check)
        defer = 'deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed)'
        patch(control, defer, defer + '.also { paused -> window?.let { ' + probe +
              '.loadCheck(it.targetMs, parameters.bufferedDurationUs, paused) } }')
    if sys.argv[2] == 'r6-tail' or (sys.argv[2] == 'r6-early' and sys.argv[1] == 'after'):
        decision = 'return current.growth.canStart(time, parameters.bufferedDurationUs)'
        patch(base+'ui/screen/SeekLoadControl.kt', decision, decision +
              '.also { if (it) ' + probe + '.earlyStart(current.targetMs, parameters.bufferedDurationUs) }')
PY
if [[ -x "$root/android/build/verify/run-media-checks.sh" || -f "$root/android/build/verify/run-media-checks.sh" ]]; then
    mkdir -p build
    if [[ ! -e build/verify ]]; then ln -s "$root/android/build/verify" build/verify; fi
    bash build/verify/run-media-checks.sh assembleDebug --offline
else
    bash gradlew assembleDebug
fi
cp app/build/outputs/apk/debug/app-debug.apk "$out/$variant.apk"
