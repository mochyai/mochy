package com.mochy.android.shared.feedback

import android.content.Context
import android.os.VibrationAttributes
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.provider.Settings
import android.util.Log
import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.staticCompositionLocalOf

/**
 * The 8 restrained semantic interaction boundaries permitted to emit haptic feedback
 * (`ANDROID-NATIVE-R2-01`). Streaming tokens, typing keystrokes, and routine list scrolling
 * never trigger haptics.
 */
enum class TactileBoundary {
    SEND_LANDING,
    THINKING_DETENT,
    MODE_TOGGLE,
    SWIPE_THRESHOLD_SNAP,
    BRANCH_SWITCH_TICK,
    CONTEXT_MENU_LIFT,
    QUESTION_NUDGE,
    RUN_ENDED,
}

/**
 * High-definition tactile feedback engine backed by Android `VibratorManager` / `Vibrator`
 * with `VibrationAttributes.USAGE_TOUCH`.
 *
 * Uses `VibrationEffect.startComposition()` primitives when supported by the actuator and falls
 * back cleanly to `EFFECT_TICK` / `EFFECT_CLICK` / `EFFECT_HEAVY_CLICK` predefined effects.
 */
class TactileEngine(
    context: Context,
    initialEnabled: Boolean = true,
) {
    private val appContext: Context = context.applicationContext
    private val vibrator: Vibrator? =
        appContext.getSystemService(VibratorManager::class.java)?.defaultVibrator

    private val touchAttributes: VibrationAttributes = VibrationAttributes.Builder()
        .setUsage(VibrationAttributes.USAGE_TOUCH)
        .build()

    @Volatile
    private var enabled: Boolean = initialEnabled

    fun setEnabled(enabled: Boolean) {
        this.enabled = enabled
    }

    fun isEnabled(): Boolean = enabled

    fun trigger(boundary: TactileBoundary) {
        if (!enabled || !isSystemHapticEnabled()) return
        val activeVibrator = vibrator ?: return
        if (!activeVibrator.hasVibrator()) return

        val effect = buildEffect(activeVibrator, boundary)
        try {
            activeVibrator.vibrate(effect, touchAttributes)
        } catch (e: SecurityException) {
            Log.w(TAG, "Missing VIBRATE permission when triggering $boundary", e)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Vibrator failed when triggering $boundary", e)
        }
    }

    @Suppress("DEPRECATION")
    private fun isSystemHapticEnabled(): Boolean = try {
        Settings.System.getInt(
            appContext.contentResolver,
            Settings.System.HAPTIC_FEEDBACK_ENABLED,
            1,
        ) != 0
    } catch (e: SecurityException) {
        Log.w(TAG, "Unable to read system haptic feedback setting", e)
        false
    }

    private fun buildEffect(activeVibrator: Vibrator, boundary: TactileBoundary): VibrationEffect =
        when (boundary) {
            TactileBoundary.SEND_LANDING -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_TICK) },
                fallbackEffectId = VibrationEffect.EFFECT_CLICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.72f)
            }

            TactileBoundary.THINKING_DETENT -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_TICK) },
                fallbackEffectId = VibrationEffect.EFFECT_TICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.55f)
            }

            TactileBoundary.MODE_TOGGLE -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_CLICK) },
                fallbackEffectId = VibrationEffect.EFFECT_CLICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_CLICK, 0.55f)
            }

            TactileBoundary.SWIPE_THRESHOLD_SNAP -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_LOW_TICK) },
                fallbackEffectId = VibrationEffect.EFFECT_HEAVY_CLICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_LOW_TICK, 0.85f)
            }

            TactileBoundary.BRANCH_SWITCH_TICK -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_TICK) },
                fallbackEffectId = VibrationEffect.EFFECT_TICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.45f)
            }

            TactileBoundary.CONTEXT_MENU_LIFT -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_QUICK_RISE) },
                fallbackEffectId = VibrationEffect.EFFECT_HEAVY_CLICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_QUICK_RISE, 0.60f)
            }

            TactileBoundary.QUESTION_NUDGE -> composeOrFallback(
                checkSupport = { activeVibrator.areAllPrimitivesSupported(VibrationEffect.Composition.PRIMITIVE_TICK) },
                fallbackEffectId = VibrationEffect.EFFECT_DOUBLE_CLICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.55f)
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.70f, QUESTION_NUDGE_GAP_MS)
            }

            TactileBoundary.RUN_ENDED -> composeOrFallback(
                checkSupport = {
                    activeVibrator.areAllPrimitivesSupported(
                        VibrationEffect.Composition.PRIMITIVE_LOW_TICK,
                        VibrationEffect.Composition.PRIMITIVE_TICK,
                    )
                },
                fallbackEffectId = VibrationEffect.EFFECT_TICK,
            ) {
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_LOW_TICK, 0.48f)
                addPrimitive(VibrationEffect.Composition.PRIMITIVE_TICK, 0.58f, RUN_ENDED_GAP_MS)
            }
        }

    private fun composeOrFallback(
        checkSupport: () -> Boolean,
        fallbackEffectId: Int,
        build: VibrationEffect.Composition.() -> Unit,
    ): VibrationEffect {
        val supported = try {
            checkSupport()
        } catch (e: RuntimeException) {
            Log.w(TAG, "Unable to query vibrator primitive support", e)
            false
        }
        return if (supported) {
            VibrationEffect.startComposition().apply(build).compose()
        } else {
            VibrationEffect.createPredefined(fallbackEffectId)
        }
    }

    private companion object {
        const val TAG: String = "TactileEngine"
        const val QUESTION_NUDGE_GAP_MS: Int = 115
        const val RUN_ENDED_GAP_MS: Int = 70
    }
}

/**
 * CompositionLocal providing the active [TactileEngine] (nullable default so Compose previews
 * and headless unit tests run without Android vibrator hardware).
 */
val LocalTactileEngine: ProvidableCompositionLocal<TactileEngine?> =
    staticCompositionLocalOf { null }
