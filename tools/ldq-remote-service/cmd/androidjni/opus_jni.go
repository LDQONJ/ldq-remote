//go:build android && cgo

package main

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>

typedef void* (*ldq_opus_encoder_create_fn)(int32_t Fs, int channels, int application, int* error);
typedef int (*ldq_opus_encoder_ctl_fn)(void* st, int request, ...);
typedef int32_t (*ldq_opus_encode_fn)(void* st, const int16_t* pcm, int frame_size, unsigned char* data, int32_t max_data_bytes);
typedef void (*ldq_opus_encoder_destroy_fn)(void* st);

static pthread_once_t ldq_opus_once = PTHREAD_ONCE_INIT;
static void* ldq_opus_dl = NULL;
static ldq_opus_encoder_create_fn ldq_fn_encoder_create = NULL;
static ldq_opus_encoder_ctl_fn ldq_fn_encoder_ctl = NULL;
static ldq_opus_encode_fn ldq_fn_encode = NULL;
static ldq_opus_encoder_destroy_fn ldq_fn_encoder_destroy = NULL;

static void ldq_opus_load_once(void) {
    void* h = dlopen("libopus.so", RTLD_NOW | RTLD_LOCAL);
    if (!h) return;
    ldq_opus_encoder_create_fn fnCreate = (ldq_opus_encoder_create_fn)dlsym(h, "opus_encoder_create");
    ldq_opus_encoder_ctl_fn fnCtl = (ldq_opus_encoder_ctl_fn)dlsym(h, "opus_encoder_ctl");
    ldq_opus_encode_fn fnEncode = (ldq_opus_encode_fn)dlsym(h, "opus_encode");
    ldq_opus_encoder_destroy_fn fnDestroy = (ldq_opus_encoder_destroy_fn)dlsym(h, "opus_encoder_destroy");
    if (!fnCreate || !fnCtl || !fnEncode || !fnDestroy) {
        dlclose(h);
        return;
    }
    ldq_opus_dl = h;
    ldq_fn_encoder_create = fnCreate;
    ldq_fn_encoder_ctl = fnCtl;
    ldq_fn_encode = fnEncode;
    ldq_fn_encoder_destroy = fnDestroy;
}

static int ldq_opus_ensure_loaded(void) {
    pthread_once(&ldq_opus_once, ldq_opus_load_once);
    return (ldq_fn_encoder_create && ldq_fn_encoder_ctl && ldq_fn_encode && ldq_fn_encoder_destroy) ? 1 : 0;
}

enum {
    LDQ_OPUS_OK = 0,
    LDQ_OPUS_APPLICATION_VOIP = 2048,
    LDQ_OPUS_SET_BITRATE_REQUEST = 4002,
    LDQ_OPUS_SET_VBR_REQUEST = 4006,
    LDQ_OPUS_SET_COMPLEXITY_REQUEST = 4010,
    LDQ_OPUS_SET_INBAND_FEC_REQUEST = 4012,
    LDQ_OPUS_SET_DTX_REQUEST = 4016,
    LDQ_OPUS_SET_SIGNAL_REQUEST = 4024,
    LDQ_OPUS_SIGNAL_VOICE = 3001
};

static jlong ldq_opus_create_voip(jint sampleRate, jint channels, jint bitrateBps) {
    if (!ldq_opus_ensure_loaded()) return 0;
    if (sampleRate <= 0 || (channels != 1 && channels != 2)) return 0;
    int32_t br = bitrateBps;
    if (br < 6000) br = 32000;
    if (br > 510000) br = 510000;
    int err = 0;
    void* enc = ldq_fn_encoder_create((int32_t)sampleRate, (int)channels, LDQ_OPUS_APPLICATION_VOIP, &err);
    if (!enc || err != LDQ_OPUS_OK) {
        if (enc) ldq_fn_encoder_destroy(enc);
        return 0;
    }
    if (ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_BITRATE_REQUEST, (int32_t)br) != LDQ_OPUS_OK ||
        ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_VBR_REQUEST, (int32_t)1) != LDQ_OPUS_OK ||
        ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_COMPLEXITY_REQUEST, (int32_t)5) != LDQ_OPUS_OK ||
        ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_INBAND_FEC_REQUEST, (int32_t)0) != LDQ_OPUS_OK ||
        ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_DTX_REQUEST, (int32_t)0) != LDQ_OPUS_OK ||
        ldq_fn_encoder_ctl(enc, LDQ_OPUS_SET_SIGNAL_REQUEST, (int32_t)LDQ_OPUS_SIGNAL_VOICE) != LDQ_OPUS_OK) {
        ldq_fn_encoder_destroy(enc);
        return 0;
    }
    return (jlong)(intptr_t)enc;
}

static jint ldq_opus_encode_pcm16le(JNIEnv* env, jlong handle, jbyteArray pcmBytes, jint frameSamples, jbyteArray outBuf) {
    if (!ldq_opus_ensure_loaded() || handle == 0 || !pcmBytes || !outBuf || frameSamples <= 0 || frameSamples > 2880) {
        return -1;
    }
    jsize pcmLen = (*env)->GetArrayLength(env, pcmBytes);
    jsize outLen = (*env)->GetArrayLength(env, outBuf);
    jsize needBytes = frameSamples * 2;
    if (pcmLen < needBytes || outLen <= 0) {
        return -2;
    }
    jbyte rawStack[5760];
    int16_t pcmStack[2880];
    unsigned char outStack[1276];
    (*env)->GetByteArrayRegion(env, pcmBytes, 0, needBytes, rawStack);
    if ((*env)->ExceptionCheck(env)) {
        return -3;
    }
    for (int i = 0; i < frameSamples; ++i) {
        uint16_t lo = (uint8_t)rawStack[i * 2];
        uint16_t hi = (uint8_t)rawStack[i * 2 + 1];
        pcmStack[i] = (int16_t)(lo | (hi << 8));
    }
    int32_t maxOut = outLen > (jsize)sizeof(outStack) ? (int32_t)sizeof(outStack) : (int32_t)outLen;
    void* enc = (void*)(intptr_t)handle;
    int32_t n = ldq_fn_encode(enc, pcmStack, (int)frameSamples, outStack, maxOut);
    if (n <= 0 || n > maxOut) {
        return (jint)(n < 0 ? n : -4);
    }
    (*env)->SetByteArrayRegion(env, outBuf, 0, (jsize)n, (const jbyte*)outStack);
    if ((*env)->ExceptionCheck(env)) {
        return -5;
    }
    return (jint)n;
}

static void ldq_opus_destroy_voip(jlong handle) {
    if (handle != 0 && ldq_opus_ensure_loaded()) {
        ldq_fn_encoder_destroy((void*)(intptr_t)handle);
    }
}
*/
import "C"

//export Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeCreate
func Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeCreate(env *C.JNIEnv, cls C.jclass, sampleRate C.jint, channels C.jint, bitrateBps C.jint) C.jlong {
	return C.ldq_opus_create_voip(sampleRate, channels, bitrateBps)
}

//export Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeEncode
func Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeEncode(env *C.JNIEnv, cls C.jclass, handle C.jlong, pcmBytes C.jbyteArray, frameSamples C.jint, outBuf C.jbyteArray) C.jint {
	return C.ldq_opus_encode_pcm16le(env, handle, pcmBytes, frameSamples, outBuf)
}

//export Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeDestroy
func Java_com_ldq_rdp_rdp_OpusMicEncoder_nativeDestroy(env *C.JNIEnv, cls C.jclass, handle C.jlong) {
	C.ldq_opus_destroy_voip(handle)
}
