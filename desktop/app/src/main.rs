//! The clrd desktop app: a tray icon, a window that shows the server's own
//! `/app`, and a small bundled page for linking this computer.
//!
//! The rules this file keeps:
//! - The device token stays in the keychain and the core. It is never given
//!   to a page, put in an address or printed.
//! - The window that shows the server's page gets no commands at all (see
//!   `capabilities/device.json`). It is signed in with a session cookie of
//!   its own, set through the web view's cookie store, not through a page.
//! - That window stays on the server it is linked to. Any other address
//!   opens in the system browser instead.
#![cfg_attr(windows, windows_subsystem = "windows")]

use clrd_core::device::{Device, View};
use clrd_core::keychain::Keychain;
use clrd_core::setting::CloseClears;
use clrd_core::update::{Update, Updater};
use clrd_core::{Engine, Error, Server, Status};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock};
use std::thread::JoinHandle;
use tauri::menu::{Menu, MenuBuilder, MenuItem, SubmenuBuilder};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::webview::cookie::Cookie;
use tauri::webview::NewWindowResponse;
use tauri::{AppHandle, Manager, RunEvent, Url, WebviewUrl, WebviewWindowBuilder};

const SOURCE: &str = "https://github.com/thejdubb02/clrd";

/// The running app, for a second start that asks this one to open.
static APP: OnceLock<AppHandle> = OnceLock::new();
/// A second start asked for the window before `APP` was set, with the link
/// it was given or an empty string. `APP` is set and read under this lock.
static ASKED: Mutex<Option<String>> = Mutex::new(None);

/// What a start was asked to do: show the window, or, given a `clrd://`
/// link, show it on the This computer page for the user to accept. The link
/// comes from the browser, where any page can send one, so it only ever
/// fills the box (see `Device::offer`).
fn asked(app: &AppHandle, link: &str) {
    if link.is_empty() {
        return open_main(app);
    }
    app.state::<Shell>().device.offer(link);
    open_device(app);
}

struct Shell {
    device: Device,
    /// The sync thread and its stop flag, while this computer is linked.
    sync: Mutex<Option<(Arc<AtomicBool>, JoinHandle<()>)>>,
    status: Mutex<Status>,
    /// The server's version, when it says (#580). Older servers do not.
    version: Mutex<Option<String>>,
    /// Why the window could not open, for the This computer page.
    note: Mutex<String>,
    /// Held while the main window is being made, so two clicks make one, and
    /// by Unlink and Retry from start to end: a window or a sync thread that
    /// one of them did not know about cannot appear while it works.
    opening: Mutex<()>,
    /// "Closing clears everywhere", read once the app knows its folder.
    close_clears: OnceLock<CloseClears>,
    /// This version runs for the first time after an update and What's new
    /// has not been opened since (#580).
    updated: AtomicBool,
}

/// The version this computer last opened What's new on, or ran first.
fn seen_file(app: &AppHandle) -> Result<std::path::PathBuf, String> {
    Ok(state_file(app)?.with_file_name("seen-version"))
}

/// How this app's version stands to the server's, for the About menu. Only
/// x.y.z is compared, a pre-release or build suffix left out; anything that
/// is not x.y.z says nothing.
fn version_note(app: &str, server: &str) -> Option<&'static str> {
    let parse = |v: &str| -> Option<(u64, u64, u64)> {
        let mut n = v.split(['-', '+']).next()?.split('.').map(str::parse);
        let v = (n.next()?.ok()?, n.next()?.ok()?, n.next()?.ok()?);
        n.next().is_none().then_some(v)
    };
    match parse(app)?.cmp(&parse(server)?) {
        std::cmp::Ordering::Less => Some("This app is older than the server"),
        std::cmp::Ordering::Greater => Some("This app is newer than the server"),
        std::cmp::Ordering::Equal => None,
    }
}

/// Where What's new opens: the linked server's history, or the project's
/// own when this computer is not linked.
fn news_url(base: Option<&str>) -> String {
    base.map_or(format!("{SOURCE}/blob/main/CHANGELOG.md"), |b| {
        format!("{b}/docs/changelog")
    })
}

fn close_clears(app: &AppHandle) -> Result<&CloseClears, String> {
    let path = state_file(app)?.with_file_name("close-clears");
    let shell = app.state::<Shell>().inner();
    Ok(shell.close_clears.get_or_init(|| CloseClears::open(path)))
}

/// One line on where things stand, for the tray and the This computer page.
fn status_line(shell: &Shell) -> String {
    let note = shell.note.lock().unwrap().clone();
    let view = shell.device.view();
    if !note.is_empty() {
        note
    } else if view.server.is_empty() {
        "Not linked".into()
    } else if view.refused {
        "The server no longer accepts this computer".into()
    } else {
        match *shell.status.lock().unwrap() {
            Status::Connected => format!("Connected to {}", view.server),
            Status::Connecting => "Connecting".into(),
            _ => "Offline, trying again".into(),
        }
    }
}

/// Opens an address in the system browser. One argument, no shell.
fn open_outside(url: &str) {
    if !(url.starts_with("https://") || url.starts_with("http://")) {
        return;
    }
    let opener = if cfg!(windows) {
        "explorer"
    } else {
        "xdg-open"
    };
    if let Ok(mut child) = std::process::Command::new(opener).arg(url).spawn() {
        std::thread::spawn(move || child.wait());
    }
}

fn same_origin(a: &Url, b: &Url) -> bool {
    a.scheme() == b.scheme()
        && a.host_str() == b.host_str()
        && a.port_or_known_default() == b.port_or_known_default()
}

fn menu(app: &AppHandle) -> tauri::Result<Menu<tauri::Wry>> {
    let shell = app.state::<Shell>();
    let quiet = |text: String| MenuItem::new(app, text, false, None::<&str>);
    let mut about = SubmenuBuilder::new(app, "About").item(&quiet(format!(
        "clrd desktop {}",
        env!("CARGO_PKG_VERSION")
    ))?);
    if shell.device.linked().is_some() {
        if let Some(v) = shell.version.lock().unwrap().as_ref() {
            about = about.item(&quiet(format!("Server {v}"))?);
            if let Some(note) = version_note(env!("CARGO_PKG_VERSION"), v) {
                about = about.item(&quiet(note.into())?);
            }
        }
    }
    about = about.text(
        "news",
        if shell.updated.load(Ordering::Relaxed) {
            concat!("What's new in ", env!("CARGO_PKG_VERSION"))
        } else {
            "What's new"
        },
    );
    let about = about.text("source", "Source code").build()?;
    MenuBuilder::new(app)
        .item(&quiet(status_line(&shell))?)
        .separator()
        .text("open", "Open clrd")
        .text("device", "This computer")
        .item(&about)
        .separator()
        .text("quit", "Quit")
        .build()
}

fn refresh_tray(app: &AppHandle) {
    if let (Some(tray), Ok(menu)) = (app.tray_by_id("tray"), menu(app)) {
        let _ = tray.set_menu(Some(menu));
        let _ = tray.set_tooltip(Some(format!(
            "clrd: {}",
            status_line(&app.state::<Shell>())
        )));
    }
}

fn on_menu(app: &AppHandle, id: &str) {
    match id {
        "open" => open_main(app),
        "device" => open_device(app),
        "news" => {
            let shell = app.state::<Shell>();
            let linked = shell.device.linked();
            open_outside(&news_url(linked.as_ref().map(|l| l.base.as_str())));
            if shell.updated.swap(false, Ordering::Relaxed) {
                if let Ok(path) = seen_file(app) {
                    let _ = std::fs::write(path, env!("CARGO_PKG_VERSION"));
                }
                refresh_tray(app);
            }
        }
        "source" => open_outside(SOURCE),
        "quit" => app.exit(0),
        _ => {}
    }
}

/// Whether a tray icon can be made. On Linux the tray crate loads its
/// library at run time and ends the whole app when it is missing, so this
/// asks first, for the same two names (libappindicator-sys 0.9).
fn tray_library() -> bool {
    #[cfg(target_os = "linux")]
    return ["libayatana-appindicator3.so.1", "libappindicator3.so.1"]
        .iter()
        // Loading a system library runs its start-up code, which is what
        // the tray crate is about to do with the same file anyway.
        .any(|name| unsafe { libloading::Library::new(name) }.is_ok());
    #[cfg(not(target_os = "linux"))]
    true
}

fn build_tray(app: &AppHandle) -> tauri::Result<()> {
    let mut tray = TrayIconBuilder::with_id("tray")
        .menu(&menu(app)?)
        .tooltip("clrd")
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| on_menu(app, event.id().as_ref()))
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                open_main(tray.app_handle());
            }
        });
    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    }
    tray.build(app).map(|_| ())
}

/// Brings a window that already exists to the front.
fn raise(app: &AppHandle, label: &str) -> bool {
    let Some(window) = app.get_webview_window(label) else {
        return false;
    };
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
    true
}

/// The This computer page: link, unlink, and what is wrong. The only window
/// with commands, and it only ever shows the page built into the app.
fn open_device(app: &AppHandle) {
    let app = app.clone();
    // Windows are made off the event loop's thread: making one from inside an
    // event handler can hang on Windows.
    std::thread::spawn(move || {
        if raise(&app, "device") {
            return;
        }
        let _ = WebviewWindowBuilder::new(&app, "device", WebviewUrl::App("index.html".into()))
            .title("clrd: this computer")
            .inner_size(460.0, 560.0)
            .on_navigation(|url| {
                url.scheme() == "tauri" || url.host_str() == Some("tauri.localhost")
            })
            .build();
    });
}

/// The window on the server's `/app`, signed in with a fresh session. Shows
/// the This computer page instead when there is nothing to sign in to.
fn open_main(app: &AppHandle) {
    let app = app.clone();
    std::thread::spawn(move || {
        let shell = app.state::<Shell>();
        let Ok(_one) = shell.opening.try_lock() else {
            return;
        };
        if raise(&app, "main") {
            return;
        }
        let made = match (
            shell.device.linked(),
            shell.device.session(&install_id(&app)),
        ) {
            (Some(linked), Ok(cookie)) => make_main(&app, &linked.base, cookie),
            (Some(linked), Err(Error::Retry(..))) => Err(format!(
                "Could not reach {}. Open clrd again in a moment.",
                linked.base
            )),
            // Not linked, or refused: the page says which.
            _ => Err(String::new()),
        };
        let failed = made.is_err();
        *shell.note.lock().unwrap() = made.err().unwrap_or_default();
        refresh_tray(&app);
        if failed {
            open_device(&app);
        }
    });
}

fn make_main(app: &AppHandle, base: &str, set_cookie: String) -> Result<(), String> {
    let origin: Url = base
        .parse()
        .map_err(|_| format!("{base} is not an address"))?;
    let start: Url = format!("{base}/app")
        .parse()
        .map_err(|_| format!("{base} is not an address"))?;
    let mut cookie = Cookie::parse(set_cookie).map_err(|e| e.to_string())?;
    // The store needs a host to file the cookie under. No end date, so the
    // web view keeps it in memory only and never writes it to disk: the next
    // start asks for a new one. The page must not read it, whatever was sent.
    cookie.set_domain(origin.host_str().unwrap_or_default().to_string());
    cookie.unset_expires();
    cookie.set_max_age(None);
    cookie.set_http_only(true);
    if origin.scheme() == "https" {
        cookie.set_secure(true);
    }

    let here = origin.clone();
    #[cfg(target_os = "linux")]
    let me = app.clone();
    let window = WebviewWindowBuilder::new(
        app,
        "main",
        WebviewUrl::External("about:blank".parse().unwrap()),
    )
    .title("clrd")
    .inner_size(1000.0, 720.0)
    .on_navigation(move |url| {
        #[cfg(target_os = "linux")]
        if url.scheme() == "clrd-theme" {
            picked(&me, url.path());
            return false;
        }
        let stays = url.as_str() == "about:blank" || same_origin(url, &here);
        if !stays {
            open_outside(url.as_str());
        }
        stays
    })
    .on_new_window(|url, _| {
        open_outside(url.as_str());
        NewWindowResponse::Deny
    });
    #[cfg(target_os = "linux")]
    let window = window.initialization_script(TELL_PICK);
    let window = window.build().map_err(|e| e.to_string())?;
    let signed_in = window
        .set_cookie(cookie)
        .and_then(|()| window.navigate(start));
    if let Err(e) = signed_in {
        let _ = window.destroy();
        return Err(e.to_string());
    }
    Ok(())
}

/// Shows nothing: system notifications on this system come in a later step.
#[cfg(not(any(target_os = "linux", windows)))]
struct Quiet;

#[cfg(not(any(target_os = "linux", windows)))]
impl clrd_core::Sink for Quiet {
    fn show(&mut self, _: &clrd_core::Notification, _: bool) {}
    fn close(&mut self, _: &str) {}
}

#[cfg(not(any(target_os = "linux", windows)))]
fn sink(_: &AppHandle, _: Arc<Server>) -> Result<Quiet, String> {
    Ok(Quiet)
}

/// System notifications, under the id the installer put on the Start menu
/// shortcut: Windows shows them for an installed app only.
#[cfg(windows)]
fn sink(app: &AppHandle, server: Arc<Server>) -> Result<clrd_core::notify::Notifier, String> {
    let close_clears = close_clears(app)?.flag();
    let (id, app) = (app.config().identifier.clone(), app.clone());
    Ok(clrd_core::notify::Notifier::new(
        &id,
        server,
        close_clears,
        move |_| open_main(&app),
    ))
}

/// System notifications, on a bus connection of their own.
#[cfg(target_os = "linux")]
fn sink(app: &AppHandle, server: Arc<Server>) -> Result<clrd_core::notify::Notifier, String> {
    let close_clears = close_clears(app)?.flag();
    let app = app.clone();
    clrd_core::instance::session_bus()
        .and_then(|conn| {
            clrd_core::notify::Notifier::new(conn, server, close_clears, move |_| open_main(&app))
        })
        .map_err(|e| format!("Notifications cannot be shown: {e}"))
}

fn state_file(app: &AppHandle) -> Result<std::path::PathBuf, String> {
    let dir = app.path().app_data_dir().map_err(|e| e.to_string())?;
    std::fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    Ok(dir.join("state.json"))
}

/// Starts following the server, if this computer is linked and not already.
fn start_sync(app: &AppHandle) {
    let shell = app.state::<Shell>();
    let mut slot = shell.sync.lock().unwrap();
    let (None, Some(linked)) = (slot.as_ref(), shell.device.linked()) else {
        return;
    };
    let stop = Arc::new(AtomicBool::new(false));
    let (app, flag) = (app.clone(), stop.clone());
    let thread = std::thread::spawn(move || {
        let shell = app.state::<Shell>();
        let server = Arc::new(Server::new(&linked.base, &linked.token));
        let engine = state_file(&app).and_then(|path| {
            let sink = sink(&app, server.clone())?;
            Engine::open(path, sink).map_err(|e| format!("The saved state cannot be read: {e}"))
        });
        let engine = match engine {
            Ok(engine) => Mutex::new(engine),
            Err(e) => {
                *shell.note.lock().unwrap() = e;
                return refresh_tray(&app);
            }
        };
        let _ = clrd_core::run(&server, &engine, &flag, |status| {
            match status {
                // Only the user unlinks: a server that is being set up again
                // answers the same way, so the keychain entry stays.
                Status::AuthFailed => shell.device.set_refused(),
                Status::Connected => *shell.version.lock().unwrap() = server.version(),
                _ => {}
            }
            *shell.status.lock().unwrap() = status;
            refresh_tray(&app);
        });
    });
    *slot = Some((stop, thread));
}

/// Stops following and waits for the thread, so nothing writes the state
/// file after this returns.
fn stop_sync(app: &AppHandle) {
    let running = app.state::<Shell>().sync.lock().unwrap().take();
    if let Some((stop, thread)) = running {
        stop.store(true, Ordering::Relaxed);
        let _ = thread.join();
    }
}

// The commands run off the event loop's thread (`async`): each may wait on
// the server or the keychain, and the page must stay usable meanwhile.

/// What the This computer page shows. Asking is also what moves a waiting
/// link forward: the moment it is approved, sync starts and the window opens.
#[tauri::command(async)]
#[allow(clippy::type_complexity)]
fn state(
    app: AppHandle,
) -> (
    View,
    String,
    bool,
    Option<(String, String)>,
    bool,
    Vec<String>,
) {
    let shell = app.state::<Shell>();
    if shell.device.poll().is_some() {
        start_sync(&app);
        open_main(&app);
    }
    // The third says something went wrong in the app itself, so the page
    // offers Retry for that too. The fourth is a link the browser handed
    // over and the server it names, for the page to put in the box. The
    // fifth is the "Closing clears everywhere" switch. The last is a custom
    // theme's colors, for the page to paint itself with.
    let noted = !shell.note.lock().unwrap().is_empty();
    let offer = shell.device.take_offer();
    let closing = close_clears(&app).is_ok_and(CloseClears::get);
    (
        shell.device.view(),
        status_line(&shell),
        noted,
        offer,
        closing,
        COLORS.lock().unwrap().clone(),
    )
}

/// Updates (#719). Only a Windows build that was given an address and a
/// public key has any: `CLRD_UPDATE_URL` and `CLRD_UPDATE_PUBKEY` when it is
/// built. A build from source has neither, asks nobody, and its page shows
/// no update controls. On Linux the package manager updates the app.
fn updater(app: &AppHandle) -> Option<Updater> {
    let updater = Updater {
        url: option_env!("CLRD_UPDATE_URL").unwrap_or_default().into(),
        pubkey: option_env!("CLRD_UPDATE_PUBKEY").unwrap_or_default().into(),
        running: env!("CARGO_PKG_VERSION").into(),
        target: "windows-x86_64".into(),
        dir: state_file(app).ok()?.parent()?.into(),
        policy: clrd_core::update::policy(),
    };
    (cfg!(windows) && updater.enabled()).then_some(updater)
}

/// Held from a check to the start of its installer. The timer and the button
/// keep the installer in one file, so one must not write it between the
/// other's signature check and its start.
static UPDATING: Mutex<()> = Mutex::new(());

/// Starts the verified installer and quits, so it can replace this app. The
/// installer starts the new version in the tray when it is done.
fn install(app: &AppHandle, updater: &Updater, update: &Update) -> Result<(), String> {
    updater
        .install(update)
        .map_err(|e| format!("The update could not be started: {e}"))?;
    app.exit(0);
    Ok(())
}

/// For the This computer page: the running version, the "Update
/// automatically" switch and whether the administrator set it, or nothing
/// in a build with no updates.
#[tauri::command(async)]
fn updates(app: AppHandle) -> Option<(&'static str, bool, bool)> {
    updater(&app).map(|u| (env!("CARGO_PKG_VERSION"), u.auto(), u.policy.is_some()))
}

#[tauri::command(async)]
fn set_auto_update(app: AppHandle, on: bool) -> Result<(), String> {
    updater(&app)
        .ok_or("This build has no updates.")?
        .set_auto(on)
        .map_err(|e| format!("The setting could not be saved: {e}"))
}

/// The Check for updates button. It asks whatever the switch says, and a
/// newer version it finds is installed: pressing it is the go-ahead.
#[tauri::command(async)]
fn check_update(app: AppHandle) -> Result<String, String> {
    let updater = updater(&app).ok_or("This build has no updates.")?;
    let _one = UPDATING.lock();
    Ok(match updater.check()? {
        Some(update) => {
            install(&app, &updater, &update)?;
            format!(
                "Installing version {}. clrd will start again.",
                update.version
            )
        }
        None => "clrd is up to date.".into(),
    })
}

/// The switch on the This computer page. Counts from the next close on.
#[tauri::command(async)]
fn set_close_clears(app: AppHandle, on: bool) -> Result<(), String> {
    close_clears(&app)?
        .set(on)
        .map_err(|e| format!("The setting could not be saved: {e}"))
}

/// "Clears everywhere" (#767), kept on the server for this device: `None`
/// hides the switch (not linked, unreachable, or a server older than it).
#[tauri::command(async)]
fn clears_everywhere(app: AppHandle) -> Option<bool> {
    let linked = app.state::<Shell>().device.linked()?;
    Server::new(&linked.base, &linked.token)
        .clears_everywhere()
        .ok()
        .flatten()
}

/// Sets it and answers with what the server kept.
#[tauri::command(async)]
fn set_clears_everywhere(app: AppHandle, on: bool) -> Result<bool, String> {
    let linked = app.state::<Shell>().device.linked().ok_or("Not linked.")?;
    Server::new(&linked.base, &linked.token)
        .set_clears_everywhere(on)
        .map_err(|e| match e {
            Error::Retry(why, _) if why.starts_with("Not changed") => why,
            e => format!("Not changed: {e}."),
        })
}

#[tauri::command(async)]
fn start(app: AppHandle, link: String, plain_ok: bool) -> Result<bool, String> {
    app.state::<Shell>()
        .device
        .start(&link, plain_ok, &install_id(&app))
}

/// This computer's id, so the server knows the device and the window again
/// after a restart. The local folder, not the roaming one: two computers on
/// one roaming Windows profile are two devices.
fn install_id(app: &AppHandle) -> String {
    app.path()
        .app_local_data_dir()
        .map(|dir| clrd_core::link::install_id(&dir))
        .unwrap_or_default()
}

#[tauri::command(async)]
fn cancel(app: AppHandle) {
    app.state::<Shell>().device.cancel();
}

#[tauri::command(async)]
fn unlink(app: AppHandle, page: tauri::WebviewWindow) {
    let shell = app.state::<Shell>();
    let _one = shell.opening.lock().unwrap();
    let base = shell.device.linked().map(|l| l.base);
    stop_sync(&app);
    shell.device.unlink();
    if shell.device.linked().is_none() {
        if let Ok(path) = state_file(&app) {
            let _ = std::fs::remove_file(path);
        }
    }
    // The session is ended on the server by now; this takes its cookie out
    // of the web view too. Asked of the page that called, which is open: a
    // window that was just destroyed never answers.
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.destroy();
    }
    if let Some(url) = base.and_then(|b| b.parse::<Url>().ok()) {
        // Only ours: a proxy in front of the server may keep its own.
        for cookie in page.cookies_for_url(url).unwrap_or_default() {
            if cookie.name() == "clrd_session" {
                let _ = page.delete_cookie(cookie);
            }
        }
    }
    *shell.version.lock().unwrap() = None;
    shell.note.lock().unwrap().clear();
    refresh_tray(&app);
}

/// Reads the keychain again and starts over, after something was wrong.
#[tauri::command(async)]
fn retry(app: AppHandle) {
    let shell = app.state::<Shell>();
    let _one = shell.opening.lock().unwrap();
    stop_sync(&app);
    shell.note.lock().unwrap().clear();
    shell.device.reload();
    start_sync(&app);
    refresh_tray(&app);
}

/// Tells the app the web Appearance pick (#760) by a navigation the window
/// turns away, so the page still gets no way to call the app. Checked once a
/// second because a change in the same tab fires no event. A custom theme
/// (#584) is light or dark by its own colors, so the page's word for it wins,
/// and its colors follow for the This computer page (#939).
#[cfg(target_os = "linux")]
const TELL_PICK: &str = r#"if (/^https?:$/.test(location.protocol)) addEventListener('load', () => {
  let last;
  const tell = () => {
    let pick = null;
    try { pick = localStorage.getItem('clrd.theme'); } catch {}
    const r = document.documentElement, custom = r.dataset.scheme;
    pick = custom || (pick === 'dark' || pick === 'light' ? pick : 'system');
    if (custom) pick += ':' + ['--background', '--foreground', '--body', '--border', '--clear', '--clear-foreground', '--destructive']
      .map(t => r.style.getPropertyValue(t).trim().slice(1)).join('-');
    if (pick !== last) { last = pick; location.href = 'clrd-theme:' + pick; }
  };
  tell();
  setInterval(tell, 1000);
});"#;

/// What the windows show: the desktop's scheme (1 dark, 2 light, 0 no
/// preference), the web pick (none is System), and whether the app chose a
/// theme itself, which is all it ever takes back.
#[cfg(target_os = "linux")]
static LOOK: Mutex<(u32, Option<bool>, bool)> = Mutex::new((0, None, false));

/// The web pick, kept so a start from the tray knows it before the window
/// opens.
#[cfg(target_os = "linux")]
fn picked(app: &AppHandle, word: &str) {
    let Some((pick, colors)) = parse_pick(word) else {
        return;
    };
    let new_colors = std::mem::replace(&mut *COLORS.lock().unwrap(), colors.clone()) != colors;
    let new_pick = std::mem::replace(&mut LOOK.lock().unwrap().1, pick) != pick;
    if !new_pick && !new_colors {
        return;
    }
    if let Ok(dir) = app.path().app_data_dir() {
        let file = dir.join("theme");
        let _ = match pick {
            Some(dark) => {
                let word = if dark { "dark" } else { "light" };
                let colors: Vec<_> = colors.iter().map(|c| &c[1..]).collect();
                let text = if colors.is_empty() {
                    word.to_string()
                } else {
                    format!("{word}:{}", colors.join("-"))
                };
                std::fs::write(file, text)
            }
            None => std::fs::remove_file(file),
        };
    }
    if new_pick {
        look(app);
    }
}

/// A pick as the page sends it and the app keeps it: `dark`, `light` or
/// `system`, then for a custom theme `:` and seven colors as hex. The colors
/// come from the server's page, so anything but seven plain colors is
/// dropped whole, and so are colors that would hide the page's text or
/// buttons (Unlink among them): ink and body on the background, and the
/// button text on clear, need 4.5:1 as SPEC section 10 asks of a palette.
#[cfg(target_os = "linux")]
fn parse_pick(text: &str) -> Option<(Option<bool>, Vec<String>)> {
    let (word, hex) = text.trim().split_once(':').unwrap_or((text.trim(), ""));
    let pick = match word {
        "dark" => Some(true),
        "light" => Some(false),
        "system" => None,
        _ => return None,
    };
    let colors: Vec<String> = hex.split('-').map(|c| format!("#{c}")).collect();
    let plain = |c: &String| c.len() == 7 && c[1..].bytes().all(|b| b.is_ascii_hexdigit());
    let readable = |c: &[String]| {
        [(1, 0), (2, 0), (5, 4)]
            .iter()
            .all(|&(fg, bg)| ratio(&c[fg], &c[bg]) >= 4.5)
    };
    let colors =
        if pick.is_some() && colors.len() == 7 && colors.iter().all(plain) && readable(&colors) {
            colors
        } else {
            Vec::new()
        };
    Some((pick, colors))
}

/// WCAG contrast of two `#rrggbb` colors, as the web inbox works it out.
#[cfg(target_os = "linux")]
fn ratio(a: &str, b: &str) -> f64 {
    let light = |hex: &str| {
        [(1, 0.2126), (3, 0.7152), (5, 0.0722)]
            .iter()
            .fold(0.0, |sum, &(i, w)| {
                let n = f64::from(u8::from_str_radix(&hex[i..i + 2], 16).unwrap_or(0)) / 255.0;
                sum + w * if n <= 0.04045 {
                    n / 12.92
                } else {
                    ((n + 0.055) / 1.055).powf(2.4)
                }
            })
    };
    let (l, r) = (light(a), light(b));
    (l.max(r) + 0.05) / (l.min(r) + 0.05)
}

/// A custom theme's colors for the This computer page (#939), in the order
/// its tokens take them: background, ink, body, line, clear, on clear,
/// signal. Empty with any other theme, and always on Windows.
static COLORS: Mutex<Vec<String>> = Mutex::new(Vec::new());

/// The pick wins; with System the desktop's word does. With neither, GTK's
/// own choice stands: setting none would turn GTK's dark off, so it is only
/// done to take back a choice the app made.
#[cfg(target_os = "linux")]
fn look(app: &AppHandle) {
    // Held until both are queued, so two callers on different threads queue
    // them in the order they decided. Neither waits on the GTK thread.
    let mut look = LOOK.lock().unwrap();
    let (os, pick, set) = &mut *look;
    let dark = pick.or(match os {
        1 => Some(true),
        2 => Some(false),
        _ => None,
    });
    if dark.is_none() && !std::mem::take(set) {
        return;
    }
    *set = dark.is_some();
    app.set_theme(dark.map(|dark| {
        if dark {
            tauri::Theme::Dark
        } else {
            tauri::Theme::Light
        }
    }));
    gtk_look(app, dark);
}

#[cfg(target_os = "linux")]
thread_local! {
    /// GTK's own dark setting (`gtk-application-prefer-dark-theme`) as it was
    /// before the app chose a theme. Setting no theme turns it off, so it is
    /// put back by hand when the app takes its choice back (#783).
    static GTK_DARK: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

/// Notes GTK's own dark setting, before the app first chooses a theme.
#[cfg(target_os = "linux")]
fn keep_gtk_dark(app: &AppHandle) {
    use gtk::prelude::GtkSettingsExt;
    let _ = app.run_on_main_thread(|| {
        if let Some(settings) = gtk::Settings::default() {
            GTK_DARK.set(settings.is_gtk_application_prefer_dark_theme());
        }
    });
}

/// A GTK theme that is dark by its name ("Adwaita-dark") keeps the window and
/// its page dark whatever the dark setting says: the web view reads the name
/// too. So while the desktop asks for light, the theme of the same name
/// without "-dark" is used, and the dark name comes back after (#703).
/// `GTK_THEME`, set by hand for one program, is that person's choice and is
/// left alone. With no theme (`dark` is None), GTK's own dark setting is put
/// back.
#[cfg(target_os = "linux")]
fn gtk_look(app: &AppHandle, dark: Option<bool>) {
    use gtk::prelude::GtkSettingsExt;
    thread_local!(static DARK: std::cell::RefCell<Option<String>> = Default::default());
    let light = dark == Some(false);
    // GTK is only touched on its own thread.
    let _ = app.run_on_main_thread(move || {
        let Some(settings) = gtk::Settings::default() else {
            return;
        };
        if dark.is_none() {
            // After the window library's own no-theme step, which turns the
            // setting off: it is queued already, but this may run before it
            // (inline when called on this thread). Idle runs after it.
            let settings = settings.clone();
            gtk::glib::idle_add_local_once(move || {
                settings.set_gtk_application_prefer_dark_theme(GTK_DARK.get());
            });
        }
        DARK.with_borrow_mut(|dark| {
            if !light {
                if let Some(name) = dark.take() {
                    // A desktop that hands GTK its theme while running (X11
                    // XSETTINGS, GNOME on Wayland) gets it back, so a theme
                    // picked later shows at once (#756). Only settings.ini
                    // is left, which cannot change while the app runs, so
                    // its name is put back as is.
                    // Called directly: gdk-rs's `Screen::setting` passes an
                    // untyped value, which GDK on X11 never fills.
                    let live = gtk::gdk::Screen::default().is_some_and(|screen| {
                        use gtk::glib::translate::{ToGlibPtr, ToGlibPtrMut};
                        let mut value = gtk::glib::Value::from_type(gtk::glib::Type::STRING);
                        // SAFETY: a live screen, a static name and a string value.
                        unsafe {
                            gtk::gdk::ffi::gdk_screen_get_setting(
                                screen.to_glib_none().0,
                                c"gtk-theme-name".as_ptr(),
                                value.to_glib_none_mut().0,
                            ) != 0
                        }
                    });
                    if live {
                        settings.reset_property("gtk-theme-name");
                    } else {
                        settings.set_gtk_theme_name(Some(&name));
                    }
                }
                return;
            }
            let name = settings.gtk_theme_name().unwrap_or_default();
            // The same two endings the web view looks for.
            if let Some(base) = name
                .strip_suffix("-dark")
                .or_else(|| name.strip_suffix("-Dark"))
            {
                settings.set_gtk_theme_name(Some(base));
                *dark = Some(name.to_string());
            }
        });
    });
}

/// How this computer shows in the server's device list.
fn computer_name() -> String {
    let name = std::fs::read_to_string("/etc/hostname")
        .ok()
        .or_else(|| std::env::var("COMPUTERNAME").ok())
        .unwrap_or_default();
    let name: String = name.trim().chars().take(60).collect();
    if name.is_empty() {
        "Desktop".into()
    } else {
        name
    }
}

fn main() {
    // One app per session. A second start asks the first to open its window
    // and leaves, which is also how the window comes back on a desktop that
    // shows no tray icons.
    // The browser starts the app with the address as an argument (`%u` in
    // the menu entry).
    let link = std::env::args()
        .skip(1)
        .find(|a| a.starts_with("clrd://"))
        .unwrap_or_default();
    // Asked before this app is up: remembered, and done at setup.
    let open = |link: String| {
        let mut early = ASKED.lock().unwrap();
        match APP.get() {
            Some(app) => asked(app, &link),
            // A plain start does not wipe a link that waits.
            None if link.is_empty() => {
                early.get_or_insert(link);
            }
            None => *early = Some(link),
        }
    };
    #[cfg(target_os = "linux")]
    let keys = match clrd_core::instance::session_bus() {
        Ok(conn) => {
            if let Ok(false) = clrd_core::instance::claim(&conn, &link, open) {
                return;
            }
            Ok(Keychain::new(conn))
        }
        Err(e) => Err(format!(
            "There is no desktop session bus, so no keychain to keep the sign-in in: {e}"
        )),
    };
    #[cfg(windows)]
    let keys = {
        if let Ok(false) = clrd_core::instance::claim(&link, open) {
            return;
        }
        Ok(Keychain::new())
    };

    let hidden = std::env::args().any(|a| a == "--hidden");
    let app = tauri::Builder::default()
        .manage(Shell {
            device: Device::new(keys, &computer_name()),
            sync: Mutex::default(),
            status: Mutex::new(Status::Connecting),
            version: Mutex::default(),
            note: Mutex::default(),
            opening: Mutex::default(),
            close_clears: OnceLock::new(),
            updated: AtomicBool::new(false),
        })
        .invoke_handler(tauri::generate_handler![
            state,
            start,
            cancel,
            unlink,
            retry,
            set_close_clears,
            clears_everywhere,
            set_clears_everywhere,
            updates,
            set_auto_update,
            check_update
        ])
        .setup(move |app| {
            let app = app.handle();
            // A first start ever shows no note: there is nothing it updated
            // from. A start on a version the user has not seen marks What's
            // new in the About menu until it is opened. A computer linked by
            // a version from before this note counts as updated.
            if let Ok(path) = seen_file(app) {
                let updated = |on: bool| app.state::<Shell>().updated.store(on, Ordering::Relaxed);
                match std::fs::read_to_string(&path) {
                    Ok(seen) => updated(seen.trim() != env!("CARGO_PKG_VERSION")),
                    Err(_) if path.with_file_name("state.json").exists() => updated(true),
                    Err(_) => {
                        let _ = std::fs::write(path, env!("CARGO_PKG_VERSION"));
                    }
                }
            }
            let tray = tray_library() && build_tray(app).is_ok();
            if !tray {
                eprintln!(
                    "clrd: no tray icon. On Linux it needs libayatana-appindicator3-1. \
                     Start clrd again to bring its window back."
                );
            }
            start_sync(app);
            // Automatic updates: at start and a few times a day, while the
            // switch is on. Off, each round asks nothing.
            if updater(app).is_some() {
                let app = app.clone();
                std::thread::spawn(move || loop {
                    // Read again each round: a policy the administrator
                    // sets while the app runs counts from the next one.
                    if let Some(mut updater) = updater(&app) {
                        let _one = UPDATING.lock();
                        let update = updater.background();
                        // Asked again after the download: the switch or
                        // the policy may have been turned off while it ran.
                        updater.policy = clrd_core::update::policy();
                        let update = update.filter(|_| updater.auto());
                        if let Some(Err(e)) = update.map(|u| install(&app, &updater, &u)) {
                            eprintln!("clrd: {e}");
                        }
                    }
                    std::thread::sleep(std::time::Duration::from_secs(6 * 60 * 60));
                });
            }
            // The windows and their title bars go light or dark with the web
            // Appearance pick, or with the desktop when the pick is System.
            #[cfg(target_os = "linux")]
            {
                let kept = app
                    .path()
                    .app_data_dir()
                    .ok()
                    .and_then(|dir| std::fs::read_to_string(dir.join("theme")).ok());
                let (pick, colors) = kept.as_deref().and_then(parse_pick).unwrap_or_default();
                LOOK.lock().unwrap().1 = pick;
                *COLORS.lock().unwrap() = colors;
                keep_gtk_dark(app);
                look(app);
                let app = app.clone();
                clrd_core::theme::follow(move |scheme| {
                    LOOK.lock().unwrap().0 = scheme;
                    look(&app);
                });
            }
            // Started by hand, or with no tray to reach it by: show a window.
            if !link.is_empty() {
                asked(app, &link);
            } else if !hidden || !tray {
                open_main(app);
            }
            // Last, so what was asked meanwhile comes after this start's own
            // link, and later asks go straight to the app.
            let mut early = ASKED.lock().unwrap();
            if let Some(link) = early.take() {
                asked(app, &link);
            }
            let _ = APP.set(app.clone());
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("the app starts");
    app.run(|_, event| {
        // Closing the last window leaves the tray app running. Quit (which
        // carries an exit code) still quits.
        if let RunEvent::ExitRequested {
            api, code: None, ..
        } = event
        {
            api.prevent_exit();
        }
    });
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_about_menu_says_which_side_is_older() {
        assert_eq!(version_note("0.1.0", "0.1.0"), None);
        assert_eq!(
            version_note("0.1.0", "0.2.0"),
            Some("This app is older than the server")
        );
        assert_eq!(
            version_note("0.10.0", "0.9.3"),
            Some("This app is newer than the server")
        );
        assert_eq!(version_note("1.2.3-rc1", "1.2.3"), None);
        assert_eq!(version_note("0.1.0", "dev"), None);
        assert_eq!(version_note("0.1", "0.1.0"), None);
        assert_eq!(version_note("0.1.0.4", "0.1.0"), None);
    }

    #[test]
    fn whats_new_opens_the_servers_history_or_the_projects() {
        assert_eq!(
            news_url(Some("https://clrd.example")),
            "https://clrd.example/docs/changelog"
        );
        assert_eq!(
            news_url(None),
            "https://github.com/thejdubb02/clrd/blob/main/CHANGELOG.md"
        );
    }
}
