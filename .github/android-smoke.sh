#!/usr/bin/env bash
# Smoke test for android-smoke.yml: install, open, wait, check the app is alive and logcat is clean.
set -euo pipefail
apk=$1
pkg=me.itsjustin.clrd

adb install -r "$apk"
adb logcat -c
adb shell monkey -p "$pkg" -c android.intent.category.LAUNCHER 1
sleep 20

adb logcat -d > logcat.txt
if ! adb shell pidof "$pkg"; then
  echo "::error::$pkg is not running 20 seconds after launch"
  tail -n 200 logcat.txt
  exit 1
fi
if grep -E "UnsatisfiedLinkError|dlopen failed|FATAL EXCEPTION" logcat.txt; then
  echo "::error::logcat shows a native library or crash error"
  exit 1
fi
# Show where the native library ended up (extracted, since it is stored compressed).
adb shell pm path "$pkg"
adb shell "ls -l \$(dirname \$(pm path $pkg | head -1 | cut -d: -f2))/lib/x86_64" || true
echo "smoke ok: $pkg running, logcat clean"
