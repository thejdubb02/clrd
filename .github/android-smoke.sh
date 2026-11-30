#!/usr/bin/env bash
# Smoke test for android-smoke.yml. Part 1: install, open, wait, check the app is alive and
# logcat is clean. Part 2 (#524): link the app to the throwaway clrd server the workflow
# started on this runner, publish a notification, check it shows on the phone, clear it
# through the API as another device, and check it leaves the tray and the app (#764).
set -euo pipefail
apk=$1
pkg=me.itsjustin.clrd
api=http://127.0.0.1:8080/api/v1 # the server, as this runner sees it
phone_server=http://10.0.2.2:8080 # the same server, as the emulator sees it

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

# ---- Part 2: one real sync round trip ----

fail() {
  echo "::error::$*"
  adb exec-out screencap -p > fail.png || true
  adb logcat -d > logcat.txt || true
  grep -oE 'text="[^"]+"' ui.xml 2>/dev/null | head -n 40 || true
  exit 1
}
call() { # call TOKEN METHOD PATH [JSON]
  curl -sS -X "$2" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' ${4:+-d "$4"} "$api$3"
}
# Each probe fails when the read fails, so a failed read never counts as "gone".
# The old dump is removed first: uiautomator can time out and still exit 0.
dump() {
  rm -f ui.xml
  adb shell rm -f /sdcard/ui.xml && adb shell uiautomator dump /sdcard/ui.xml >/dev/null && adb pull /sdcard/ui.xml ui.xml >/dev/null
}
on_screen() { dump && grep -qF "text=\"$1\"" ui.xml; }
off_screen() { dump && ! grep -qF "text=\"$1\"" ui.xml; }
tray() { tray=$(adb shell dumpsys notification --noredact); }
in_tray() { tray && grep -qF "$1" <<<"$tray"; }
off_tray() { tray && ! grep -qF "$1" <<<"$tray"; }
tap() { # tap the centre of the view whose text is exactly $1
  local b x1 y1 x2 y2
  for _ in $(seq 20); do
    b=""
    if dump; then b=$(grep -oE "text=\"$1\"[^>]*bounds=\"\[[0-9]+,[0-9]+\]\[[0-9]+,[0-9]+\]\"" ui.xml | head -1 | grep -oE '[0-9]+' | tail -4 | tr '\n' ' ') || b=""; fi
    if [ -n "${b:-}" ]; then
      read -r x1 y1 x2 y2 <<<"$b"
      adb shell input tap $(((x1 + x2) / 2)) $(((y1 + y2) / 2))
      return
    fi
    sleep 1
  done
  fail "no \"$1\" on screen to tap"
}
wait_for() { # wait_for SECONDS WHAT COMMAND...
  local s=$1 what=$2
  shift 2
  for _ in $(seq "$s"); do "$@" && return; sleep 1; done
  fail "$what (after ${s}s)"
}

# Link: the browser side makes a code, the app opens the clrd:// link, the person says Yes,
# the browser side approves once the app has claimed it.
code=$(call "$CLRD_WEB_TOKEN" POST /link | jq -r .code)
[[ -n $code && $code != null ]] || fail "POST /link gave no code"
adb shell am start -a android.intent.action.VIEW -d "'clrd://link?server=$phone_server&code=$code'" "$pkg" >/dev/null
tap Yes
claimed() { [ "$(call "$CLRD_WEB_TOKEN" GET "/link/$code" | jq -r .state)" = claimed ]; }
wait_for 30 "the app never claimed the link code" claimed
call "$CLRD_WEB_TOKEN" POST "/link/$code/approve" >/dev/null
wait_for 30 "the app never said it was linked" on_screen "Phone linked. Syncing now."
tap OK
tap Inbox # a fresh install opens on Settings

# Publish, then see it in the tray and in the app.
title="smoke $(date +%s)"
id=$(call "$CLRD_WEB_TOKEN" POST /notifications "{\"topic\":\"smoke\",\"title\":\"$title\",\"message\":\"sync check\"}" | jq -r .id)
[[ -n $id && $id != null ]] || fail "publish gave no id"
wait_for 60 "the notification never reached the tray" in_tray "$title"
wait_for 30 "the notification card never showed in the app" on_screen "$title"

# Clear it as another device, then it must leave the tray and the app.
curl -fsS -X POST -H "Authorization: Bearer $CLRD_OTHER_TOKEN" "$api/notifications/$id/dismiss" >/dev/null || fail "dismiss as another device failed"
wait_for 30 "the cleared notification stayed in the tray" off_tray "$title"
wait_for 30 "the cleared card stayed in the app" off_screen "$title"
adb logcat -d > logcat.txt
grep -q "FATAL EXCEPTION" logcat.txt && fail "the app crashed during the sync check"
echo "sync ok: published, shown on the phone, cleared by another device, gone from the phone"
