//! The sync proof for the desktop core, against the fake server in `common`:
//! live changes, offline catch-up, a pruned log, a new database, a restart
//! and a refused token.

mod common;

use clrd_core::{Engine, Error, Next, Notification, Server, Status};
use common::{settle, state_path, wait, Client, Fake, Recorder, TOKEN};
use serde_json::json;

fn has(log: &[String], line: &str) -> bool {
    log.iter().any(|l| l == line)
}

fn ws_requests(fake: &Fake) -> Vec<String> {
    fake.requests()
        .into_iter()
        .filter(|r| r.contains("/api/v1/ws"))
        .collect()
}

fn list_requests(fake: &Fake) -> usize {
    fake.requests()
        .iter()
        .filter(|r| r.starts_with("GET /api/v1/notifications?"))
        .count()
}

/// A client that has caught up with everything published so far.
fn connected(fake: &Fake, path: &std::path::Path) -> Client {
    let c = Client::start(&fake.base, path, TOKEN);
    wait("connected", || c.last_status() == Some(Status::Connected));
    c
}

#[test]
fn live_show_and_clear_from_another_device() {
    let fake = Fake::start();
    let c = connected(&fake, &state_path());
    fake.publish("a", json!({}));
    wait("a shows", || has(&c.log.log(), "show a alert"));
    fake.set_state("a", "dismissed");
    wait("a closes", || has(&c.log.log(), "close a"));
    assert_eq!(c.log.log(), ["show a alert", "close a"]);
}

#[test]
fn dismiss_here_reaches_the_server_and_comes_back() {
    let fake = Fake::start();
    let c = connected(&fake, &state_path());
    fake.publish("a", json!({}));
    wait("a shows", || has(&c.log.log(), "show a alert"));
    Server::new(&fake.base, TOKEN)
        .dismiss("a", "desktop_button")
        .unwrap();
    assert_eq!(
        fake.dismissed(),
        [("a".to_string(), "desktop_button".to_string())]
    );
    wait("a closes", || has(&c.log.log(), "close a"));
}

#[test]
fn offline_catch_up_replays_from_the_last_seq() {
    let fake = Fake::start();
    fake.publish("a", json!({}));
    let c = connected(&fake, &state_path());
    assert_eq!(c.log.log(), ["show a alert"]);

    fake.offline();
    wait("offline noticed", || {
        c.last_status() != Some(Status::Connected)
    });
    fake.publish("b", json!({}));
    fake.publish("c", json!({})); // made and cleared while offline
    fake.set_state("c", "dismissed");
    fake.set_state("a", "dismissed"); // cleared on another device
    fake.online();

    wait("caught up", || {
        has(&c.log.log(), "close a") && has(&c.log.log(), "show b alert")
    });
    wait("connected again", || {
        c.last_status() == Some(Status::Connected)
    });
    assert!(
        !c.log
            .log()
            .iter()
            .any(|l| l.ends_with(" c") || l.contains(" c ")),
        "c must never show: {:?}",
        c.log.log()
    );
    // Replay, not a refetch: the reconnect asked for what came after seq 1.
    assert!(
        ws_requests(&fake).iter().any(|r| r.contains("since=1 ")),
        "{:?}",
        ws_requests(&fake)
    );
    assert_eq!(list_requests(&fake), 0);
    assert_eq!(c.engine.lock().unwrap().seq(), fake.seq());
}

#[test]
fn repeated_resets_back_off_before_fetching_again() {
    let fake = Fake::start();
    fake.force_resets(usize::MAX);
    let c = Client::start(&fake.base, &state_path(), TOKEN);
    wait("the immediate retries fetched their lists", || {
        list_requests(&fake) >= 2
    });
    // The normal initial backoff is at least 500 ms.
    std::thread::sleep(std::time::Duration::from_millis(100));
    assert_eq!(list_requests(&fake), 2);
    assert_ne!(c.last_status(), Some(Status::Connected));
}

#[test]
fn a_single_reset_reconnects_without_going_offline() {
    let fake = Fake::start();
    fake.force_resets(1);
    let c = connected(&fake, &state_path());
    assert_eq!(list_requests(&fake), 1);
    assert!(!c.status.lock().unwrap().contains(&Status::Offline));
}

#[test]
fn pruned_log_falls_back_to_the_open_list() {
    let fake = Fake::start();
    fake.publish("a", json!({}));
    let c = connected(&fake, &state_path());

    fake.offline();
    wait("offline noticed", || {
        c.last_status() != Some(Status::Connected)
    });
    fake.publish("b", json!({}));
    fake.set_state("a", "dismissed");
    fake.prune();
    fake.online();

    wait("caught up", || {
        has(&c.log.log(), "close a") && has(&c.log.log(), "show b quiet")
    });
    assert_eq!(list_requests(&fake), 1);
    wait("cursor is the list's", || {
        c.engine.lock().unwrap().seq() == fake.seq()
    });
}

#[test]
fn new_epoch_drops_what_the_old_server_showed() {
    let fake = Fake::start();
    fake.publish("a", json!({}));
    let c = connected(&fake, &state_path());
    assert_eq!(c.log.log(), ["show a alert"]);

    // Same seq as the client holds, so only the epoch gives it away.
    fake.new_database(fake.seq());
    wait("a closes", || has(&c.log.log(), "close a"));
    assert_eq!(list_requests(&fake), 1);
    wait("connected again", || {
        c.last_status() == Some(Status::Connected)
    });
    fake.publish("b", json!({}));
    wait("b shows", || has(&c.log.log(), "show b alert"));
}

#[test]
fn restart_restores_quietly_and_catches_up() {
    let fake = Fake::start();
    let path = state_path();
    fake.publish("a", json!({}));
    fake.publish("b", json!({}));
    let mut first = connected(&fake, &path);
    first.stop().unwrap();

    fake.set_state("a", "dismissed"); // cleared while the app was closed
    let second = connected(&fake, &path);
    wait("a closes", || has(&second.log.log(), "close a"));
    // What was open comes back without a second alert.
    assert_eq!(
        second.log.log(),
        ["show a quiet", "show b quiet", "close a"]
    );
    assert!(
        ws_requests(&fake).last().unwrap().contains("since=2 "),
        "{:?}",
        ws_requests(&fake)
    );
}

#[test]
fn refused_token_stops_for_good() {
    let fake = Fake::start();
    let mut c = Client::start(
        &fake.base,
        &state_path(),
        "clrd_wrongtoken000000000000000000000",
    );
    wait("auth failed", || {
        c.last_status() == Some(Status::AuthFailed)
    });
    settle();
    assert_eq!(
        ws_requests(&fake).len(),
        1,
        "a refused token must not be retried"
    );
    assert!(matches!(c.stop(), Err(Error::Auth)));
}

#[test]
fn an_older_server_has_no_version_and_nothing_breaks() {
    let fake = Fake::start();
    let server = Server::new(&fake.base, TOKEN);
    assert_eq!(server.version(), None);
    fake.set_version("0.1.0");
    assert_eq!(server.version().as_deref(), Some("0.1.0"));
    // It goes on a menu line, so nothing that is not a version.
    fake.set_version("<b>0.1.0</b>");
    assert_eq!(server.version(), None);
    // The version is public: the token is not sent to ask for it.
    assert!(fake.heads().iter().all(|h| !h.contains(TOKEN)));
}

/// Keeps every log line at the most talkative level, as a debug build of the
/// app with logging turned all the way up would.
struct Lines(std::sync::Mutex<Vec<String>>);

impl log::Log for Lines {
    fn enabled(&self, _: &log::Metadata) -> bool {
        true
    }
    fn log(&self, r: &log::Record) {
        self.0.lock().unwrap().push(r.args().to_string());
    }
    fn flush(&self) {}
}

static LINES: Lines = Lines(std::sync::Mutex::new(Vec::new()));

#[test]
fn token_is_never_in_a_url_a_log_or_a_debug_print() {
    // The only test that sets a logger, so this cannot fail as "already set".
    log::set_logger(&LINES).unwrap();
    log::set_max_level(log::LevelFilter::Trace);
    let fake = Fake::start();
    fake.publish("a", json!({}));
    let c = connected(&fake, &state_path());
    let server = Server::new(&fake.base, TOKEN);
    server.list_open().unwrap();
    server.dismiss("a", "desktop_button").unwrap();
    wait("a closes", || has(&c.log.log(), "close a"));
    assert!(fake.requests().len() >= 3);
    for line in fake.requests() {
        assert!(
            !line.contains(TOKEN) && !line.contains("auth="),
            "token in a URL: {line}"
        );
    }
    assert!(!format!("{server:?}").contains(TOKEN));
    for line in LINES.0.lock().unwrap().iter() {
        assert!(
            !line.contains(TOKEN) && !line.contains("Bearer"),
            "token in a log line: {line}"
        );
    }
}

// The engine alone, fed frames by hand.

fn live_engine() -> (Engine<Recorder>, Recorder, std::path::PathBuf) {
    let (log, path) = (Recorder::default(), state_path());
    let mut e = Engine::open(path.clone(), log.clone()).unwrap();
    assert_eq!(
        e.handle(r#"{"type":"ready","seq":0,"epoch":"e1"}"#)
            .unwrap(),
        Next::Ready
    );
    (e, log, path)
}

fn frame(seq: u64, kind: &str, id: &str, extra: serde_json::Value) -> String {
    let mut n = json!({"id": id, "state": "active", "seq": seq});
    n.as_object_mut()
        .unwrap()
        .extend(extra.as_object().cloned().unwrap());
    json!({"seq": seq, "type": kind, "notification": n}).to_string()
}

#[test]
fn alert_rules() {
    let (mut e, log, _) = live_engine();
    e.handle(&frame(1, "created", "a", json!({}))).unwrap();
    e.handle(&frame(2, "updated", "a", json!({}))).unwrap(); // an edit is quiet
    e.handle(&frame(3, "repeat", "a", json!({}))).unwrap(); // a live repeat rings
    e.handle(&frame(4, "state", "a", json!({"state": "acknowledged"})))
        .unwrap(); // stays, quietly
    e.handle(&frame(5, "created", "s", json!({"silenced": true})))
        .unwrap(); // a silence matched
    e.handle(&frame(6, "state", "a", json!({"state": "snoozed"})))
        .unwrap();
    e.handle(&frame(7, "state", "a", json!({"state": "active"})))
        .unwrap(); // the snooze ended
    e.handle(&frame(
        8,
        "state",
        "s",
        json!({"state": "some_future_state"}),
    ))
    .unwrap();
    assert_eq!(
        log.log(),
        [
            "show a alert",
            "show a quiet",
            "show a alert",
            "show a quiet",
            "show s quiet",
            "close a",
            "show a alert",
            "close s"
        ]
    );
    assert_eq!(e.seq(), 8);
}

#[test]
fn a_repeat_missed_while_offline_does_not_ring() {
    let (mut e, log, _) = live_engine();
    e.handle(&frame(1, "created", "a", json!({}))).unwrap();
    e.connecting();
    e.handle(&frame(2, "repeat", "a", json!({}))).unwrap();
    assert_eq!(
        e.handle(r#"{"type":"ready","seq":2,"epoch":"e1"}"#)
            .unwrap(),
        Next::Ready
    );
    assert_eq!(log.log(), ["show a alert", "show a quiet"]);
}

#[test]
fn check_only_and_recovery_sync_quietly() {
    let (mut e, log, _) = live_engine();
    let check = |seq| {
        let mut ev: serde_json::Value = serde_json::from_str(&frame(
            seq,
            "updated",
            "a",
            json!({"checked_at":"2026-12-13T14:32:00Z"}),
        ))
        .unwrap();
        ev["check_only"] = json!(true);
        ev.to_string()
    };
    // An empty client can catch up with a heartbeat after an old create was pruned.
    e.connecting();
    e.handle(&check(1)).unwrap();
    e.handle(r#"{"type":"ready","seq":1}"#).unwrap();
    e.handle(&check(2)).unwrap();
    let recovery = json!({"state":"resolved","recovered_at":"2026-12-13T14:34:00Z"});
    e.handle(&frame(3, "state", "a", recovery)).unwrap();
    e.handle(&frame(4, "state", "a", json!({"state": "dismissed"})))
        .unwrap();
    assert_eq!(
        log.log(),
        ["show a quiet", "show a quiet", "show a quiet", "close a"]
    );
}

/// After a reset (a resubscribed topic, a pruned log, a new epoch) the open
/// list is shown quietly, as Android does and SPEC section 2.3 says: one
/// reset must not ring for every open card at once.
#[test]
fn the_open_list_after_a_reset_is_quiet() {
    let (mut e, log, _) = live_engine();
    e.handle(&frame(1, "created", "a", json!({}))).unwrap();
    let card = |id: &str| Notification {
        id: id.into(),
        state: "active".into(),
        ..Default::default()
    };
    e.replace_all(vec![card("a"), card("b")], 9, "e1".into())
        .unwrap();
    assert_eq!(log.log(), ["show a alert", "show a quiet", "show b quiet"]);
}

/// A card hidden and shown again while this computer was offline (#646) is
/// a fresh show, as it was on the computers that were online.
#[test]
fn a_snooze_that_ended_while_offline_alerts_on_catch_up() {
    let (mut e, log, _) = live_engine();
    for id in ["a", "b", "c", "d", "e"] {
        e.handle(&frame(1, "created", id, json!({}))).unwrap();
    }
    log.clear();
    e.connecting();
    // a: snoozed, woken, then edited. The edit does not undo the wake.
    e.handle(&frame(2, "state", "a", json!({"state": "snoozed"})))
        .unwrap();
    e.handle(&frame(3, "state", "a", json!({}))).unwrap();
    e.handle(&frame(4, "updated", "a", json!({}))).unwrap();
    // b: dismissed and reopened under a silence, then a repeat after the
    // silence ended. The repeat does not make the quiet reopen an alert.
    e.handle(&frame(5, "state", "b", json!({"state": "dismissed"})))
        .unwrap();
    e.handle(&frame(6, "state", "b", json!({"silenced": true})))
        .unwrap();
    e.handle(&frame(6, "repeat", "b", json!({}))).unwrap();
    // c: only edited, never hidden.
    e.handle(&frame(7, "updated", "c", json!({}))).unwrap();
    // d: woken and snoozed again.
    e.handle(&frame(8, "state", "d", json!({}))).unwrap();
    e.handle(&frame(9, "state", "d", json!({"state": "snoozed"})))
        .unwrap();
    // e: dismissed and reopened.
    e.handle(&frame(10, "state", "e", json!({"state": "dismissed"})))
        .unwrap();
    e.handle(&frame(11, "state", "e", json!({}))).unwrap();
    e.handle(r#"{"type":"ready","seq":11,"epoch":"e1"}"#)
        .unwrap();
    assert_eq!(
        log.log(),
        [
            "show a alert",
            "show b quiet",
            "show c quiet",
            "close d",
            "show e alert"
        ]
    );

    // A replay that never reached `ready` leaves nothing behind for the next.
    log.clear();
    e.connecting();
    e.handle(&frame(12, "state", "a", json!({"state": "snoozed"})))
        .unwrap();
    e.connecting();
    e.handle(&frame(13, "updated", "a", json!({}))).unwrap();
    e.handle(r#"{"type":"ready","seq":13,"epoch":"e1"}"#)
        .unwrap();
    assert_eq!(log.log(), ["show a quiet"]);
}

#[test]
fn marks_and_unknown_types_show_nothing() {
    let (mut e, log, _) = live_engine();
    assert_eq!(
        e.handle(r#"{"type":"mark","seq":4,"mark_id":"x"}"#)
            .unwrap(),
        Next::Continue
    );
    assert_eq!(e.seq(), 4, "a mark moves the cursor");
    assert_eq!(
        e.handle(r#"{"type":"settings","settings":{}}"#).unwrap(),
        Next::Continue
    );
    assert_eq!(
        e.handle(r#"{"type":"from_the_future","seq":9}"#).unwrap(),
        Next::Continue
    );
    assert_eq!(e.seq(), 4);
    assert!(log.log().is_empty());
}

#[test]
fn a_bad_frame_is_an_error_and_moves_nothing() {
    let (mut e, log, _) = live_engine();
    assert!(e.handle("not json").is_err());
    assert!(e.handle(r#"{"type":"created","seq":3}"#).is_err());
    assert_eq!(e.seq(), 0);
    assert!(log.log().is_empty());
}

#[test]
fn a_replay_from_another_epoch_is_thrown_away() {
    let (mut e, log, _) = live_engine();
    e.connecting();
    e.handle(&frame(1, "created", "x", json!({}))).unwrap();
    assert_eq!(
        e.handle(r#"{"type":"ready","seq":1,"epoch":"e2"}"#)
            .unwrap(),
        Next::Reset
    );
    assert!(
        log.log().is_empty(),
        "nothing from the other database may show"
    );
    assert_eq!(e.seq(), 0);
}

#[cfg(unix)]
#[test]
fn state_file_is_private_and_survives_reopen() {
    use std::os::unix::fs::PermissionsExt;
    let (mut e, _, path) = live_engine();
    e.handle(&frame(1, "created", "a", json!({}))).unwrap();
    assert_eq!(
        std::fs::metadata(&path).unwrap().permissions().mode() & 0o777,
        0o600
    );
    let log = Recorder::default();
    let again = Engine::open(path, log.clone()).unwrap();
    assert_eq!(again.seq(), 1);
    assert_eq!(log.log(), ["show a quiet"]);
}

/// Clears everywhere (#767): set by this device's own id, carried to its
/// window session, and what the server kept wins over what was sent.
#[test]
fn clears_everywhere_sets_this_device_and_its_window() {
    let fake = Fake::start();
    let server = Server::new(&fake.base, TOKEN);
    assert_eq!(server.clears_everywhere().unwrap(), Some(true));

    assert!(!server.set_clears_everywhere(false).unwrap());
    let puts: Vec<String> = fake
        .requests()
        .into_iter()
        .filter(|r| r.starts_with("PUT "))
        .collect();
    assert_eq!(
        puts,
        [
            "PUT /api/v1/devices/dev-this/clears HTTP/1.1",
            "PUT /api/v1/devices/dev-window/clears HTTP/1.1"
        ]
    );
    assert_eq!(
        fake.clears().get("dev-other"),
        None,
        "another device is left alone"
    );
    assert_eq!(server.clears_everywhere().unwrap(), Some(false));

    // The server keeps on: the window follows that, not the click.
    fake.keep_clears(true);
    assert!(server.set_clears_everywhere(false).unwrap());
    assert_eq!(fake.clears().get("dev-window"), Some(&true));
}

#[test]
fn a_refused_clears_change_is_said_and_is_not_a_dead_sign_in() {
    let fake = Fake::start();
    let server = Server::new(&fake.base, TOKEN);
    fake.refuse_clears("approve_denied");
    match server.set_clears_everywhere(false) {
        Err(Error::Retry(why, _)) => assert!(
            why.starts_with("Not changed: the server lets only an allowed device"),
            "{why}"
        ),
        other => panic!("{other:?}"),
    }
    fake.refuse_clears("forbidden");
    match server.set_clears_everywhere(false) {
        Err(Error::Retry(why, _)) => assert!(why.contains("limited to some topics"), "{why}"),
        other => panic!("{other:?}"),
    }
    assert!(fake.clears().is_empty());
}

#[test]
fn an_older_server_hides_the_switch() {
    let fake = Fake::start();
    fake.old_clears();
    assert_eq!(
        Server::new(&fake.base, TOKEN).clears_everywhere().unwrap(),
        None
    );
}
