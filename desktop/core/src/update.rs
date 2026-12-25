//! Updates for the installed app (#719).
//!
//! The build is given an address and a public key. The address serves a small
//! JSON feed (the shape Tauri's updater uses) that names the newest version,
//! where its installer is, and the installer's minisign signature. An
//! installer is kept and run only when that signature verifies against the
//! key and is for the very version the feed names, and that version is newer
//! than the running one. A build with no address or no key never asks.
//!
//! Nothing here knows the linked server or its token: the requests are made
//! by a client of their own and carry no sign-in of any kind.

use std::collections::HashMap;
use std::path::PathBuf;
use std::time::Duration;

use base64::Engine as _;
use minisign_verify::{PublicKey, Signature};

/// The feed is a few hundred bytes and the installer about 1.5 MB. Anything
/// far past that is not ours, and is dropped before it fills memory.
const FEED_MAX: u64 = 64 * 1024;
const PACKAGE_MAX: u64 = 64 * 1024 * 1024;

/// The version an automatic update last started the installer for.
const TRIED: &str = "update-tried";

/// Automatic updates are on by default: a build with an address only ever
/// runs what the key signed, and a build without one never asks. This empty
/// file in the app's folder turns them off, which is also how a setup script
/// or an administrator does it.
const NO_AUTO: &str = "no-auto-update";

/// What this computer's administrator set for every user (#725): the number
/// (DWORD) `AutoUpdate` under `HKLM\Software\Policies\clrd`. 0 is off, any
/// other number is on, and with no such number the switch is the user's.
#[cfg(windows)]
pub fn policy() -> Option<bool> {
    use windows_sys::Win32::System::Registry::{
        RegGetValueW, HKEY_LOCAL_MACHINE, RRF_RT_REG_DWORD,
    };
    let wide = |s: &str| s.encode_utf16().chain([0]).collect::<Vec<u16>>();
    let (key, name) = (wide("Software\\Policies\\clrd"), wide("AutoUpdate"));
    let (mut value, mut size) = (0u32, 4u32);
    // SAFETY: both names end in a zero, and `value` has the four bytes that
    // `size` says and that the asked-for type fills.
    let status = unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
            key.as_ptr(),
            name.as_ptr(),
            RRF_RT_REG_DWORD,
            std::ptr::null_mut(),
            (&raw mut value).cast(),
            &mut size,
        )
    };
    (status == 0).then_some(value != 0)
}

#[cfg(not(windows))]
pub fn policy() -> Option<bool> {
    None
}

pub struct Updater {
    /// Where the feed is. Empty: this build has no updates.
    pub url: String,
    /// The minisign public key file, base64, as `tauri signer` prints it.
    pub pubkey: String,
    /// The running version.
    pub running: String,
    /// This system's name in the feed, `windows-x86_64`.
    pub target: String,
    /// The app's own folder: the verified installer and [`TRIED`] live here.
    pub dir: PathBuf,
    /// What [`policy`] said. Set, it is the switch, whatever the user chose.
    pub policy: Option<bool>,
}

/// A newer version, downloaded and verified.
#[derive(Debug)]
pub struct Update {
    pub version: String,
    pub file: PathBuf,
}

#[derive(serde::Deserialize)]
struct Feed {
    version: String,
    platforms: HashMap<String, Package>,
}

#[derive(serde::Deserialize)]
struct Package {
    signature: String,
    url: String,
}

impl Updater {
    /// Whether this build was given somewhere to ask and a key to check with.
    pub fn enabled(&self) -> bool {
        !self.url.is_empty() && !self.pubkey.is_empty()
    }

    /// The Check for updates button: asks whatever the switch says.
    pub fn check(&self) -> Result<Option<Update>, String> {
        self.fetch("")
    }

    /// The "Update automatically" switch: what the administrator set, or
    /// else on unless [`NO_AUTO`] is there.
    pub fn auto(&self) -> bool {
        self.policy
            .unwrap_or_else(|| !self.dir.join(NO_AUTO).exists())
    }

    /// Refused while the administrator set it: the user's choice would not
    /// count, and must not come back by itself when the policy is lifted.
    pub fn set_auto(&self, on: bool) -> std::io::Result<()> {
        if self.policy.is_some() {
            return Err(std::io::Error::other(
                "this computer's administrator set it",
            ));
        }
        let file = self.dir.join(NO_AUTO);
        match if on {
            std::fs::remove_file(file)
        } else {
            std::fs::write(file, "")
        } {
            Err(e) if !on || e.kind() != std::io::ErrorKind::NotFound => Err(e),
            _ => Ok(()),
        }
    }

    /// The timer's check. With the switch off it asks nothing at all. A
    /// version whose installer was already started once is not fetched
    /// again, so an install that keeps failing cannot restart the app in a
    /// loop; the button still tries it.
    pub fn background(&self) -> Option<Update> {
        if !self.auto() {
            return None;
        }
        let tried = std::fs::read_to_string(self.dir.join(TRIED)).unwrap_or_default();
        self.fetch(tried.trim()).ok().flatten()
    }

    fn fetch(&self, skip: &str) -> Result<Option<Update>, String> {
        if !self.enabled() {
            return Ok(None);
        }
        let key = PublicKey::decode(&text(&self.pubkey)?).map_err(|e| e.to_string())?;
        // No release yet: GitHub has no newest release to point at.
        let Some(feed) = self.get(&self.url, FEED_MAX)? else {
            return Ok(None);
        };
        let feed: Feed = serde_json::from_slice(&feed)
            .map_err(|e| format!("the update feed could not be read: {e}"))?;
        if feed.version == skip || !newer(&feed.version, &self.running) {
            return Ok(None);
        }
        let package = feed
            .platforms
            .get(&self.target)
            .ok_or("the update feed has no package for this system")?;
        let signature = Signature::decode(&text(&package.signature)?).map_err(|e| e.to_string())?;
        // The feed itself is not signed, so its version alone proves nothing:
        // a feed could name an old, properly signed installer as "9.9.9" to
        // take the app back. The signer writes the version into the signed
        // comment, and that one has to agree.
        let signed = signature
            .trusted_comment()
            .split('\t')
            .find_map(|field| field.strip_prefix("version:"));
        if signed != Some(feed.version.as_str()) {
            return Err("the update is signed as another version".into());
        }
        let bytes = self
            .get(&package.url, PACKAGE_MAX)?
            .ok_or("the update server answered 404")?;
        // Checks the file and the comment read above, both against the key.
        key.verify(&bytes, &signature, false)
            .map_err(|_| "the update's signature does not match")?;
        let file = self.dir.join("clrd-update.exe");
        std::fs::write(&file, bytes).map_err(|e| format!("the update could not be kept: {e}"))?;
        Ok(Some(Update {
            version: feed.version,
            file,
        }))
    }

    /// Nothing for a 404.
    fn get(&self, url: &str, max: u64) -> Result<Option<Vec<u8>>, String> {
        let mut answer = crate::client::agent(Duration::from_secs(120))
            .get(url)
            .config()
            // Downloads are often handed on to a file host.
            .max_redirects(5)
            // An HTTPS feed requires HTTPS for both requests and all redirects.
            .https_only(is_https(&self.url) || is_https(url))
            .build()
            .call()
            .map_err(|e| format!("the update server could not be reached: {e}"))?;
        if answer.status() == 404 {
            return Ok(None);
        }
        if answer.status() != 200 {
            return Err(format!("the update server answered {}", answer.status()));
        }
        answer
            .body_mut()
            .with_config()
            .limit(max)
            .read_to_vec()
            .map(Some)
            .map_err(|e| format!("the update could not be read: {e}"))
    }

    /// Starts the verified installer: no questions (`/P`), as an update
    /// (`/UPDATE`, which keeps the shortcuts as they are), and the app
    /// started again in the tray once it has succeeded (`/R`). The caller
    /// quits once this returns, so the installer can replace the running
    /// file. An installer that fails starts nothing: the app stays closed
    /// until it is opened again.
    pub fn install(&self, update: &Update) -> std::io::Result<()> {
        // Kept first: an installer that was started is never started by the
        // timer a second time.
        let tried = self.dir.join(TRIED);
        std::fs::write(&tried, &update.version)?;
        std::process::Command::new(&update.file)
            .args(["/P", "/UPDATE", "/R", "/ARGS", "--hidden"])
            .spawn()
            .map(drop)
            // One that never started restarts nothing, so the timer may try
            // it again, say once a virus scanner has let the file go.
            .inspect_err(|_| drop(std::fs::remove_file(tried)))
    }
}

/// The key and each signature are a short text file, sent as base64.
fn text(base64: &str) -> Result<String, String> {
    base64::engine::general_purpose::STANDARD
        .decode(base64.trim())
        .ok()
        .and_then(|bytes| String::from_utf8(bytes).ok())
        .ok_or_else(|| "the update's key or signature is not readable".into())
}

fn is_https(url: &str) -> bool {
    url.get(..8)
        .is_some_and(|prefix| prefix.eq_ignore_ascii_case("https://"))
}

/// Plain dotted numbers only. Anything else is never newer.
// ponytail: no pre-release tags (1.0.0-beta); add when a release has one.
fn newer(version: &str, than: &str) -> bool {
    let parts = |v: &str| {
        v.split('.')
            .map(|n| n.parse().ok())
            .collect::<Option<Vec<u64>>>()
    };
    matches!((parts(version), parts(than)), (Some(a), Some(b)) if a > b)
}

#[cfg(test)]
mod tests {
    #[test]
    fn newer_compares_numbers_not_text() {
        use super::newer;
        assert!(newer("0.10.0", "0.9.0"));
        assert!(newer("1.0.0", "0.9.9"));
        assert!(!newer("0.1.0", "0.1.0"));
        assert!(!newer("0.1.0", "0.2.0"));
        assert!(!newer("9.9.9-beta", "0.1.0"));
        assert!(!newer("", "0.1.0"));
    }
}

#[cfg(test)]
mod transport_tests {
    use super::*;
    use std::io::{Read, Write};

    #[test]
    fn an_https_feed_cannot_download_an_http_package() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let package = format!("http://{}/package", listener.local_addr().unwrap());
        std::thread::spawn(move || {
            let (mut conn, _) = listener.accept().unwrap();
            let _ = conn.read(&mut [0; 2048]);
            let _ = conn.write_all(
                b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
            );
        });
        let updater = Updater {
            url: "https://example.org/feed".into(),
            pubkey: String::new(),
            running: String::new(),
            target: String::new(),
            dir: PathBuf::new(),
            policy: None,
        };
        assert!(updater.get(&package, PACKAGE_MAX).is_err());
    }
}
