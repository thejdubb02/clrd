package me.itsjustin.clrd

import android.app.Activity
import android.app.AlertDialog
import android.app.KeyguardManager
import android.content.DialogInterface
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.view.View
import android.view.WindowManager

/**
 * A lock-screen alert with no message contents. The normal inbox still requires unlocking.
 * The activity is its own listener, so the APK carries no extra lambda classes (#298).
 */
class UrgentAlertActivity : Activity(), DialogInterface.OnDismissListener, View.OnClickListener {
    private lateinit var dialog: AlertDialog

    @Suppress("DEPRECATION")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT >= 27) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        } else {
            window.addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON)
        }
        dialog = AlertDialog.Builder(this)
            .setTitle(R.string.channel_p5)
            .setPositiveButton(R.string.tray_open, null)
            .setNegativeButton(android.R.string.cancel, null)
            .setOnDismissListener(this)
            .show()
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(this)
    }

    override fun onDismiss(d: DialogInterface) = finish()

    /** Open: unlock first, then show the inbox. The dialog stays up until the unlock succeeds. */
    override fun onClick(v: View) {
        getSystemService(KeyguardManager::class.java).requestDismissKeyguard(this, object : KeyguardManager.KeyguardDismissCallback() {
            override fun onDismissSucceeded() {
                startActivity(Intent(this@UrgentAlertActivity, MainActivity::class.java).setData(intent.data)
                    .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP))
                dialog.dismiss()
            }
        })
    }
}
