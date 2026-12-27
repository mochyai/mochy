package com.mochy.android.shared.feedback

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioTrack
import android.util.Log
import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.staticCompositionLocalOf

/**
 * Ambient UI micro-sound engine (`ANDROID-NATIVE-R2-02`) backed by static `AudioTrack` buffers
 * synthesized in memory by [PcmWaveSynthesizer].
 *
 * Strictly uses `USAGE_ASSISTANCE_SONIFICATION` / `CONTENT_TYPE_SONIFICATION` and never requests
 * audio focus, ensuring active music, podcasts, and videos are neither interrupted nor ducked.
 */
class AmbientSoundEngine(
    context: Context,
    initialEnabled: Boolean = true,
) {
    private val audioManager: AudioManager? =
        context.applicationContext.getSystemService(AudioManager::class.java)

    private val lock = Any()

    @Volatile
    private var enabled: Boolean = initialEnabled

    private var released: Boolean = false
    private var sendPopTrack: AudioTrack? = null
    private var completionChimeTrack: AudioTrack? = null

    fun setEnabled(enabled: Boolean) {
        this.enabled = enabled
    }

    fun isEnabled(): Boolean = enabled

    fun playSendPop() {
        if (!canEmitSound()) return
        synchronized(lock) {
            if (released || !canEmitSound()) return
            val track = sendPopTrack ?: createStaticTrack(PcmWaveSynthesizer.synthesizeSendPop())
                ?.also { sendPopTrack = it }
                ?: return
            playStaticTrack(track, soundLabel = "send_pop")
        }
    }

    fun playCompletionChime() {
        if (!canEmitSound()) return
        synchronized(lock) {
            if (released || !canEmitSound()) return
            val track = completionChimeTrack
                ?: createStaticTrack(PcmWaveSynthesizer.synthesizeCompletionChime())
                    ?.also { completionChimeTrack = it }
                ?: return
            playStaticTrack(track, soundLabel = "completion_chime")
        }
    }

    fun release() {
        synchronized(lock) {
            if (released) return
            released = true
            releaseTrackSafely(sendPopTrack, soundLabel = "send_pop")
            releaseTrackSafely(completionChimeTrack, soundLabel = "completion_chime")
            sendPopTrack = null
            completionChimeTrack = null
        }
    }

    private fun canEmitSound(): Boolean {
        if (!enabled) return false
        val manager = audioManager ?: return false
        return manager.ringerMode == AudioManager.RINGER_MODE_NORMAL
    }

    private fun createStaticTrack(pcm: ShortArray): AudioTrack? {
        if (pcm.isEmpty()) return null
        val attributes = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_ASSISTANCE_SONIFICATION)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
            .build()
        val format = AudioFormat.Builder()
            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
            .setSampleRate(PcmWaveSynthesizer.SAMPLE_RATE_HZ)
            .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
            .build()
        val bufferSizeBytes = pcm.size * Short.SIZE_BYTES
        return try {
            val track = AudioTrack.Builder()
                .setAudioAttributes(attributes)
                .setAudioFormat(format)
                .setBufferSizeInBytes(bufferSizeBytes)
                .setTransferMode(AudioTrack.MODE_STATIC)
                .build()
            if (track.state != AudioTrack.STATE_INITIALIZED) {
                Log.w(TAG, "AudioTrack failed to initialize (state=${track.state})")
                track.release()
                return null
            }
            val written = track.write(pcm, 0, pcm.size, AudioTrack.WRITE_BLOCKING)
            if (written < 0) {
                Log.w(TAG, "AudioTrack static buffer write failed (code=$written)")
                track.release()
                return null
            }
            track
        } catch (e: IllegalStateException) {
            Log.w(TAG, "AudioTrack creation failed due to illegal state", e)
            null
        } catch (e: UnsupportedOperationException) {
            Log.w(TAG, "AudioTrack creation unsupported on this device configuration", e)
            null
        }
    }

    private fun playStaticTrack(track: AudioTrack, soundLabel: String) {
        try {
            if (track.playState == AudioTrack.PLAYSTATE_PLAYING) {
                track.stop()
            }
            track.reloadStaticData()
            track.play()
        } catch (e: IllegalStateException) {
            Log.w(TAG, "Unable to play ambient sound '$soundLabel'", e)
        } catch (e: UnsupportedOperationException) {
            Log.w(TAG, "Ambient sound '$soundLabel' unsupported on this AudioTrack", e)
        }
    }

    private fun releaseTrackSafely(track: AudioTrack?, soundLabel: String) {
        if (track == null) return
        try {
            if (track.playState == AudioTrack.PLAYSTATE_PLAYING) {
                track.stop()
            }
            track.release()
        } catch (e: IllegalStateException) {
            Log.w(TAG, "Error releasing AudioTrack '$soundLabel'", e)
        }
    }

    private companion object {
        const val TAG: String = "AmbientSoundEngine"
    }
}

/**
 * CompositionLocal providing the active [AmbientSoundEngine] (nullable default so Compose previews
 * and headless unit tests run without Android audio hardware).
 */
val LocalAmbientSoundEngine: ProvidableCompositionLocal<AmbientSoundEngine?> =
    staticCompositionLocalOf { null }
