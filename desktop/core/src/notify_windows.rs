//! The Windows side of `notify`: toasts, which also sit in the notification
//! centre after they leave the screen.
//!
//! Windows shows a toast only for an app it knows by a Start menu shortcut
//! carrying the app's id, which the installer makes. A build run from the
//! source tree has none: each toast is then refused, logged and skipped.

use super::{civil_from_days, toast_xml, Signal};
use crate::engine::Notification;
use std::collections::HashMap;
use std::ptr;
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering};
use std::sync::{mpsc, Arc, Mutex};
use windows::core::{h, IInspectable, Interface, Ref, Result, HSTRING};
use windows::Data::Xml::Dom::XmlDocument;
use windows::Foundation::TypedEventHandler;
use windows::UI::Notifications::{
    ToastActivatedEventArgs, ToastDismissalReason, ToastDismissedEventArgs, ToastNotification,
    ToastNotificationManager,
};
use windows_sys::Win32::Foundation::SYSTEMTIME;
use windows_sys::Win32::System::Time::{
    GetTimeZoneInformationForYear, SystemTimeToTzSpecificLocalTime, TIME_ZONE_INFORMATION,
};

pub(super) fn local_hour_minute(unix: i64) -> Option<(u32, u32)> {
    let (year, month, day) = civil_from_days(unix.div_euclid(86_400));
    let second = unix.rem_euclid(86_400);
    let utc = SYSTEMTIME {
        wYear: year.try_into().ok()?,
        wMonth: month as u16,
        wDay: day as u16,
        wHour: (second / 3600) as u16,
        wMinute: (second % 3600 / 60) as u16,
        wSecond: (second % 60) as u16,
        ..Default::default()
    };
    let mut zone = TIME_ZONE_INFORMATION::default();
    // SAFETY: zone is writable. NULL selects the machine's active time zone.
    if unsafe { GetTimeZoneInformationForYear(utc.wYear, ptr::null(), &mut zone) } == 0 {
        return None;
    }
    let mut local = SYSTEMTIME::default();
    // SAFETY: All pointers refer to initialized time structures.
    let ok = unsafe { SystemTimeToTzSpecificLocalTime(&zone, &utc, &mut local) };
    (ok != 0).then_some((local.wHour.into(), local.wMinute.into()))
}

/// All our toasts are in one group, so a tag is only ever matched to ours.
const GROUP: &HSTRING = h!("clrd");

/// Our id for a toast to its tag (the clrd id) and the toast itself, which
/// has to be kept for its events to arrive.
type Toasts = Arc<Mutex<HashMap<u32, (HSTRING, ToastNotification)>>>;

pub struct Os {
    app_id: HSTRING,
    close_clears: Arc<AtomicBool>,
    tx: mpsc::Sender<Signal>,
    /// Windows gives a toast no number, so we count. Each showing gets a
    /// new one: an event from a toast that has since been replaced then
    /// matches nothing.
    last: AtomicU32,
    toasts: Toasts,
}

impl Os {
    pub fn new(app_id: &str, close_clears: Arc<AtomicBool>, tx: mpsc::Sender<Signal>) -> Self {
        let os = Self {
            app_id: app_id.into(),
            close_clears,
            tx,
            last: AtomicU32::new(0),
            toasts: Arc::default(),
        };
        // What an earlier run left in the notification centre: nothing
        // listens to those any more, and the open ones are shown again.
        os.stop();
        os
    }

    /// Shows `n`, in place of the toast we know as `replaces` (0 for none),
    /// and gives our id for the new one.
    pub fn notify(
        &self,
        n: &Notification,
        alert: bool,
        replaces: u32,
        line: Option<&str>,
    ) -> Result<u32> {
        let os_id = self.last.fetch_add(1, Ordering::Relaxed) + 1;
        let xml = XmlDocument::new()?;
        xml.LoadXml(&toast_xml(n, alert, line).into())?;
        let toast = ToastNotification::CreateToastNotification(&xml)?;
        // The same tag takes the place of the one before it.
        let tag = HSTRING::from(n.id.as_str());
        toast.SetTag(&tag)?;
        toast.SetGroup(GROUP)?;
        // A quiet one goes straight to the notification centre.
        toast.SetSuppressPopup(!alert)?;

        // Windows calls these on threads of its own: they only hand on.
        let (tx, clears) = (self.tx.clone(), self.close_clears.clone());
        let (toasts, app_id) = (Arc::downgrade(&self.toasts), self.app_id.clone());
        toast.Dismissed(&TypedEventHandler::new(
            move |_, args: Ref<ToastDismissedEventArgs>| {
                // Only a close by the user counts. One that timed out is
                // still in the notification centre, and still ours.
                if args.ok()?.Reason()? == ToastDismissalReason::UserCanceled {
                    // Closed here means gone here: Windows may keep a closed
                    // toast in the notification centre, where nothing of
                    // ours would ever take it down.
                    // The lock is held to the end: a newer toast with the
                    // same tag is shown under it, so it is never the one
                    // removed here.
                    if let Some(toasts) = toasts.upgrade() {
                        if let Some((tag, _)) = toasts.lock().unwrap().remove(&os_id) {
                            let _ = ToastNotificationManager::History()
                                .and_then(|h| h.RemoveGroupedTagWithId(&tag, GROUP, &app_id));
                        }
                    }
                    // The setting as it is now, as the close arrives (#685).
                    let _ = tx.send(Signal::Closed(os_id, clears.load(Ordering::Relaxed)));
                }
                Ok(())
            },
        ))?;
        let tx = self.tx.clone();
        toast.Activated(&TypedEventHandler::new(
            move |_, args: Ref<IInspectable>| {
                // The Clear button says "clear"; a click on the toast says
                // what `launch` holds, and anything but "clear" opens.
                let key = args
                    .ok()
                    .and_then(|a| a.cast::<ToastActivatedEventArgs>())
                    .and_then(|a| a.Arguments())
                    .map(|a| a.to_string())
                    .unwrap_or_default();
                let _ = tx.send(Signal::Action(os_id, key));
                Ok(())
            },
        ))?;

        // Locked before it shows, so a close of this toast, or of the one it
        // replaces, is handled wholly before or wholly after.
        let mut toasts = self.toasts.lock().unwrap();
        ToastNotificationManager::CreateToastNotifierWithId(&self.app_id)?.Show(&toast)?;
        toasts.remove(&replaces);
        toasts.insert(os_id, (tag, toast));
        Ok(os_id)
    }

    /// Takes the toast off the screen and out of the notification centre.
    pub fn close(&self, os_id: u32) {
        let Some((tag, toast)) = self.toasts.lock().unwrap().remove(&os_id) else {
            return;
        };
        // Hide is for one still on screen, the history for one that left it.
        let _ = ToastNotificationManager::CreateToastNotifierWithId(&self.app_id)
            .and_then(|n| n.Hide(&toast));
        let _ = ToastNotificationManager::History()
            .and_then(|h| h.RemoveGroupedTagWithId(&tag, GROUP, &self.app_id));
    }

    /// Takes down everything of ours.
    // ponytail: a toast clicked while the app is not running does nothing,
    // and Windows may not report a click on one in the notification centre
    // even while it runs. Both need a COM activator registered by the
    // installer; a start clears the old ones instead.
    pub fn stop(&self) {
        self.toasts.lock().unwrap().clear();
        let _ = ToastNotificationManager::History().and_then(|h| h.ClearWithId(&self.app_id));
    }
}
