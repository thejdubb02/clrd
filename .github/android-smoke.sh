#!/usr/bin/env bash
# Smoke test for android-smoke.yml. Part 1: install, open, wait, check the app is alive and
# logcat is clean. Part 2 (#524): link the app to the throwaway clrd server the workflow
# started on this runner, then run each sync scenario as its own named group, so a failure
# names itself in the log and in the artifact file names.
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

# ---- Part 2: sync scenarios ----

step=setup
fail() { # keeps a screenshot, the screen text and logcat, named after the scenario
  local slug=${step//[^a-zA-Z0-9]/-}
  echo "::error::[$step] $*"
  adb exec-out screencap -p > "fail-$slug.png" || true
  adb logcat -d > logcat.txt || true
  cp ui.xml "ui-$slug.xml" 2>/dev/null || true
  grep -oE 'text="[^"]+"' ui.xml 2>/dev/null | head -n 40 || true
  exit 1
}
call() { # call TOKEN METHOD PATH [JSON]
  curl -sS -X "$2" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' ${4:+-d "$4"} "$api$3"
}
publish() { # publish TOPIC TITLE [EXTRA_JSON_FIELDS]: prints the new id (sent as the second token: the phone is linked under the first, and the server refuses a reply to a request from its own token tree)
  local id
  id=$(call "$CLRD_OTHER_TOKEN" POST /notifications "{\"topic\":\"$1\",\"title\":\"$2\",\"message\":\"sync check\"${3:+,$3}}" | jq -r .id)
  [[ -n $id && $id != null ]] || fail "publishing \"$2\" gave no id"
  echo "$id"
}
field() { call "$CLRD_OTHER_TOKEN" GET "/notifications/$1" | jq -r ".$2"; } # field ID NAME, as another device sees it
is() { [ "$(field "$1" "$2")" = "$3" ]; } # is ID FIELD VALUE
sent() { off_screen Send || { tap Send; false; }; } # the reply box closed, tapping Send again if not
claimed() { [ "$(call "$CLRD_WEB_TOKEN" GET "/link/$1" | jq -r .state)" = claimed ]; } # claimed CODE
# Each probe fails when the read fails, so a failed read never counts as "gone".
# The old dump is removed first: uiautomator can time out and still exit 0.
dump() {
  rm -f ui.xml
  adb shell rm -f /sdcard/ui.xml && adb shell uiautomator dump /sdcard/ui.xml >/dev/null && adb pull /sdcard/ui.xml ui.xml >/dev/null
}
on_screen() { dump && grep -qF "text=\"$1\"" ui.xml; }
off_screen() { dump && ! grep -qF "text=\"$1\"" ui.xml; }
no_cards() { dump && ! grep -qF 'text="Clear"' ui.xml; }
tray() { tray=$(adb shell dumpsys notification --noredact); }
in_tray() { tray && grep -qF "$1" <<<"$tray"; }
off_tray() { tray && ! grep -qF "$1" <<<"$tray"; }
bounds() { # bounds PATTERN: "x1 y1 x2 y2" of the first view in ui.xml matching PATTERN
  local b
  b=$(grep -oE "$1[^>]*bounds=\"\[[0-9]+,[0-9]+\]\[[0-9]+,[0-9]+\]\"" ui.xml | head -1 | grep -oE '[0-9]+' | tail -4 | tr '\n' ' ') || return 1
  [ -n "$b" ] && echo "$b"
}
tap_on() { # tap the centre of the first view matching PATTERN, waiting up to 20s for it
  local b x1 y1 x2 y2
  for _ in $(seq 20); do
    if dump && b=$(bounds "$1"); then
      read -r x1 y1 x2 y2 <<<"$b"
      adb shell input tap $(((x1 + x2) / 2)) $(((y1 + y2) / 2))
      return
    fi
    sleep 1
  done
  fail "nothing matching $1 on screen to tap"
}
tap() { tap_on "text=\"$1\""; } # tap the view whose text is exactly $1
wait_for() { # wait_for SECONDS WHAT COMMAND...
  local s=$1 what=$2
  shift 2
  for _ in $(seq "$s"); do "$@" && return; sleep 1; done
  fail "$what (after ${s}s)"
}
airplane() { adb shell cmd connectivity airplane-mode "$1"; } # enable or disable
swipe_tray() { # open the shade and swipe the entry titled $1 away, as a person would
  local b x1 y1 x2 y2 w y
  adb shell cmd statusbar expand-notifications
  sleep 2
  wait_for 10 "\"$1\" is not in the open shade" on_screen "$1"
  b=$(bounds "text=\"$1\"") || fail "no bounds for \"$1\" in the shade"
  read -r x1 y1 x2 y2 <<<"$b"
  w=$(adb shell wm size | grep -oE '[0-9]+x[0-9]+' | tail -1 | cut -dx -f1)
  y=$(((y1 + y2) / 2))
  adb shell input swipe $((w / 10)) "$y" $((w * 9 / 10)) "$y" 300
  sleep 1
  adb shell cmd statusbar collapse
}
reset() { # back online, nothing open on the server, no cards on the phone, Inbox showing
  local id ids
  airplane disable >/dev/null 2>&1 || true
  adb shell cmd statusbar collapse >/dev/null 2>&1 || true
  ids=$(call "$CLRD_OTHER_TOKEN" GET "/notifications?state=open&limit=200" | jq -er ".notifications[].id") || [ $? = 4 ] || fail "could not list what is open on the server"
  for id in $ids; do
    call "$CLRD_OTHER_TOKEN" POST "/notifications/$id/dismiss" | jq -e ".state == \"dismissed\"" >/dev/null || fail "could not dismiss $id"
  done
  tap Inbox
  wait_for 30 "cards from an earlier scenario stayed on the phone" no_cards
}
failed=()
scenario() { # scenario NAME FUNCTION [ISSUE]: with ISSUE, a failure is reported as known-failing
  local rc
  echo "::group::$1"
  set +e
  (
    set -e
    step=$1
    [ "$2" = link ] || reset
    "$2"
  )
  rc=$?
  set -e
  echo "::endgroup::"
  if [ "$rc" = 0 ]; then
    echo "PASS: $1"
  elif [ -n "${3:-}" ]; then
    echo "::warning::KNOWN FAILING (#$3): $1"
  else
    echo "::error::FAIL: $1"
    failed+=("$1")
  fi
}

link() {
  # The browser side makes a code, the app opens the clrd:// link, the person says Yes,
  # the browser side approves once the app has claimed it.
  local code
  code=$(call "$CLRD_WEB_TOKEN" POST /link | jq -r .code)
  [[ -n $code && $code != null ]] || fail "POST /link gave no code"
  adb shell am start -a android.intent.action.VIEW -d "'clrd://link?server=$phone_server&code=$code'" "$pkg" >/dev/null
  tap Yes
  wait_for 30 "the app never claimed the link code" claimed "$code"
  call "$CLRD_WEB_TOKEN" POST "/link/$code/approve" >/dev/null
  wait_for 30 "the app never said it was linked" on_screen "Phone linked. Syncing now."
  tap OK
  tap Inbox # a fresh install opens on Settings
}

remote_clear() { # #764: a clear by another device leaves the phone's tray and app
  local t id
  t="remote clear $(date +%s)"
  id=$(publish smoke "$t")
  wait_for 60 "the notification never reached the tray" in_tray "$t"
  wait_for 30 "the notification card never showed in the app" on_screen "$t"
  call "$CLRD_OTHER_TOKEN" POST "/notifications/$id/dismiss" | jq -e '.state == "dismissed"' >/dev/null || fail "dismiss as another device failed"
  wait_for 30 "the cleared notification stayed in the tray" off_tray "$t"
  wait_for 30 "the cleared card stayed in the app" off_screen "$t"
}

swipe_survives_restart() { # #994: a shade swipe still holds after the process is killed
  local ta tb a
  ta="swiped $(date +%s)"
  tb="kept $(date +%s)"
  a=$(publish s994a "$ta")
  publish s994b "$tb" >/dev/null
  wait_for 60 "\"$ta\" never reached the tray" in_tray "$ta"
  wait_for 60 "\"$tb\" never reached the tray" in_tray "$tb"
  swipe_tray "$ta"
  wait_for 10 "the shade swipe did not remove \"$ta\"" off_tray "$ta"
  is "$a" state active || fail "a shade swipe changed the server state; it should only hide it on this phone (#265)"
  sleep 1
  adb shell am force-stop "$pkg"
  adb shell monkey -p "$pkg" -c android.intent.category.LAUNCHER 1 >/dev/null
  # Force-stop empties the tray, so the unswiped one coming back shows the app has reposted.
  wait_for 60 "after the restart the app never put the unswiped \"$tb\" back in the tray" in_tray "$tb"
  sleep 5
  off_tray "$ta" || fail "the swiped \"$ta\" came back to the tray after the restart (#994)"
  tap Inbox
  wait_for 30 "the swiped notification left the app; a swipe should only hide it in the tray" on_screen "$ta"
}

offline_clear() { # #993: a Clear made offline reaches the server once back online
  local t id
  t="offline clear $(date +%s)"
  id=$(publish s993a "$t")
  wait_for 60 "the card never showed in the app" on_screen "$t"
  airplane enable
  sleep 3
  tap Clear
  wait_for 10 "the card stayed in the app after Clear while offline" off_screen "$t"
  sleep 5
  is "$id" state active || fail "the server saw the Clear while airplane mode was on, so the phone was not offline"
  airplane disable
  wait_for 60 "the offline Clear never reached the server" is "$id" state dismissed
  wait_for 30 "the cleared notification stayed in the tray" off_tray "$t"
}

offline_undo() { # #993: Undo while offline brings the card back, and it stays back once online
  local t id
  t="offline undo $(date +%s)"
  id=$(publish s993b "$t")
  wait_for 60 "the card never showed in the app" on_screen "$t"
  airplane enable
  sleep 3
  tap Clear
  tap Undo
  wait_for 15 "Undo while offline did not bring the card back" on_screen "$t"
  airplane disable
  sleep 20 # long enough for the queue to drain and any late answer to arrive
  is "$id" state active || fail "after Undo and back online the server shows $(field "$id" state), not active"
  on_screen "$t" || fail "the card left the app again once back online"
  wait_for 30 "the card is back in the app but not in the tray" in_tray "$t"
}

phone_clear() { # the core claim, phone to everywhere: a Clear on the phone shows on the server
  local t id
  t="phone clear $(date +%s)"
  id=$(publish s-phone "$t")
  wait_for 60 "the card never showed in the app" on_screen "$t"
  tap Clear
  wait_for 30 "the server never showed the phone's Clear" is "$id" state dismissed
  wait_for 30 "the cleared notification stayed in the tray" off_tray "$t"
}

undo_keeps_snooze() { # #473: Clear then Undo on a snoozed row leaves it snoozed until the same time
  local t id until
  t="snoozed $(date +%s)"
  id=$(publish s473 "$t")
  until=$(call "$CLRD_WEB_TOKEN" POST "/notifications/$id/snooze" '{"for":"1h"}' | jq -r .snooze_until)
  [[ -n $until && $until != null ]] || fail "snoozing through the API gave no snooze_until"
  tap Snoozed
  wait_for 60 "the snoozed card never showed on the Snoozed tab" on_screen "$t"
  tap Clear
  tap Undo
  wait_for 30 "the snoozed card did not come back after Undo" on_screen "$t"
  sleep 10 # the Clear and its Undo both reach the server first
  is "$id" state snoozed || fail "after Undo the server shows $(field "$id" state), not snoozed"
  is "$id" snooze_until "$until" || fail "after Undo snooze_until is $(field "$id" snooze_until), not $until"
}

reply_box() { # #153: a typed answer from the app's reply box reaches the server
  local t id text phone
  # A linked phone starts denied for approval requests; the allowed token that linked it may raise it (#187).
  phone=$(call "$CLRD_WEB_TOKEN" GET "/devices?all=1" | jq -er '[.devices[] | select(.kind == "phone")][0].id') || fail "the server lists no linked phone"
  call "$CLRD_WEB_TOKEN" PUT "/devices/$phone/approve" '{"approve":"allowed"}' | jq -e '.approve == "allowed"' >/dev/null || fail "could not let the phone answer approval requests"
  t="question $(date +%s)"
  text="smoke-answer-$(date +%s)"
  id=$(publish s153 "$t" '"actions":[{"label":"Yes","reply":"yes"},{"label":"Other","reply":"other","text":true}]')
  wait_for 60 "the card never showed in the app" on_screen "$t"
  tap "$t" # opening the card shows its answers
  tap Other
  tap_on 'class="android.widget.EditText"'
  adb shell input text "$text"
  tap Send
  wait_for 20 "the reply box stayed open after Send" sent # the first tap can land while the keyboard is still settling
  wait_for 30 "the server never got the typed answer" is "$id" reply_text "$text"
  is "$id" reply other || fail "the answer reached the server as $(field "$id" reply), not other"
}

scenario "link the phone to the server" link
[ ${#failed[@]} = 0 ] || exit 1
scenario "another device clears: gone from the phone (#764)" remote_clear
scenario "shade swipe survives a force-stop (#994)" swipe_survives_restart
scenario "Clear offline reaches the server when back online (#993)" offline_clear
scenario "Undo while offline brings the card back (#993)" offline_undo
scenario "Clear on the phone shows dismissed on the server" phone_clear
scenario "Undo after Clear keeps a snooze (#473)" undo_keeps_snooze
scenario "reply box answer reaches the server (#153)" reply_box

step=end
adb logcat -d > logcat.txt
grep -q "FATAL EXCEPTION" logcat.txt && fail "the app crashed during the scenarios"
[ ${#failed[@]} = 0 ] || { echo "::error::failed: ${failed[*]}"; exit 1; }
echo "all scenarios passed"
