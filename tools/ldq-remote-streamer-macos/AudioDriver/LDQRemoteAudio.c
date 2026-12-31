// LDQRemoteAudio.c — CoreAudio HAL AudioServerPlugIn virtual microphone driver for macOS.
//
// Exposes two AudioDevices under one virtual AudioBox:
//   1. "LDQ Remote Microphone"      (UID: com.ldq.remote.audio.mic)
//      Visible input-only (1 ch mono, 48 kHz Float32). Never appears in output/speaker lists.
//   2. "LDQ Remote Microphone Feed" (UID: com.ldq.remote.audio.feed)
//      Hidden output-only (kAudioDevicePropertyIsHidden = 1, 1 ch mono, 48 kHz Float32).
//      Opened exclusively by ldq-remote-streamer via kAudioHardwarePropertyTranslateUIDToDevice.
//
// A lock-free SPSC ring buffer bridges WriteMix(Feed) -> ReadInput(Mic) with 40 ms prefill,
// bounded burst trimming, and 4 ms underrun fade-out/fade-in to prevent clicks/buzz.

#include <CoreAudio/AudioServerPlugIn.h>
#include <CoreFoundation/CoreFoundation.h>
#include <mach/mach_time.h>
#include <os/lock.h>
#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>

#define kLDQ_PlugInBundleID         "com.ldq.remote.audio"
#define kLDQ_BoxUID                 "com.ldq.remote.audio.box"
#define kLDQ_MicDeviceUID           "com.ldq.remote.audio.mic"
#define kLDQ_FeedDeviceUID          "com.ldq.remote.audio.feed"

#define kLDQ_SampleRate             48000.0
#define kLDQ_ZeroTimeStampPeriod    16384u

// Lock-free ring buffer parameters at 48 kHz mono (power-of-two capacity).
// Network jitter buffering (~40 ms) is handled in ldq-remote-streamer; the HAL bridge
// only keeps ~1-2 IO cycles to absorb phase offset between Feed and Mic IO threads.
#define kLDQ_RingCapacity           32768u  // ~682 ms
#define kLDQ_RingMask               (kLDQ_RingCapacity - 1u)
#define kLDQ_RingPrefillFrames      512u    // ~10.7 ms (1 default IO cycle)
#define kLDQ_RingMaxBurstFrames     4800u   // 100 ms overrun cap
#define kLDQ_RingTrimTargetFrames   2048u   // ~42.7 ms target after trim
#define kLDQ_FadeFrames             192u    // 4 ms @ 48 kHz

// Read-only custom property on kObjectID_PlugIn returning 7x UInt32 telemetry:
//   [version, writeCalls, writeFrames, writePeakMilli, readCalls, readFrames, readPeakMilli]
#define kLDQ_DriverStatusSelector   'ldqs'
#define kLDQ_DriverTelemetryVersion 1u

enum {
    kObjectID_PlugIn           = kAudioObjectPlugInObject,  // 1
    kObjectID_Box              = 2,
    kObjectID_MicDevice        = 3,
    kObjectID_MicInputStream   = 4,
    kObjectID_FeedDevice       = 5,
    kObjectID_FeedOutputStream = 6,
};

static AudioServerPlugInHostRef gHost = NULL;
static _Atomic uint32_t gRefCount = 0;
static os_unfair_lock gStateLock = OS_UNFAIR_LOCK_INIT;

static Float64 gHostTicksPerFrame = 0.0;
static uint32_t gMicIOClients = 0;
static uint32_t gFeedIOClients = 0;
static uint64_t gMicAnchorHostTime = 0;
static uint64_t gFeedAnchorHostTime = 0;

// Lock-free SPSC ring buffer (written by Feed WriteMix, read by Mic ReadInput).
static Float32 gRingSamples[kLDQ_RingCapacity];
static _Atomic uint64_t gRingWritePos = 0;
static _Atomic uint64_t gRingReadPos = 0;
static _Atomic uint32_t gRingResetGen = 1;

// Consumer-thread-only smoothing state (accessed exclusively in Mic ReadInput).
static uint32_t gConsumerSeenGen = 0;
static Boolean gConsumerPrimed = false;
static Boolean gConsumerInUnderrun = true;
static Float32 gConsumerLastSample = 0.0f;

// Diagnostic counters for self-test / health checks.
static _Atomic uint32_t gStatWriteCalls = 0;
static _Atomic uint32_t gStatWriteFrames = 0;
static _Atomic uint32_t gStatWritePeakMilli = 0;
static _Atomic uint32_t gStatReadCalls = 0;
static _Atomic uint32_t gStatReadFrames = 0;
static _Atomic uint32_t gStatReadPeakMilli = 0;

static void RingReset(void) {
    atomic_fetch_add_explicit(&gRingResetGen, 1, memory_order_acq_rel);
    uint64_t w = atomic_load_explicit(&gRingWritePos, memory_order_acquire);
    atomic_store_explicit(&gRingReadPos, w, memory_order_release);
}

static void RingPush(const Float32* src, uint32_t frames) {
    if (!src || frames == 0) return;
    if (frames > kLDQ_RingTrimTargetFrames) {
        src += (frames - kLDQ_RingTrimTargetFrames);
        frames = kLDQ_RingTrimTargetFrames;
    }
    uint64_t w = atomic_load_explicit(&gRingWritePos, memory_order_relaxed);
    uint64_t r = atomic_load_explicit(&gRingReadPos, memory_order_acquire);
    uint64_t used = (w >= r) ? (w - r) : 0;
    if (used + frames > kLDQ_RingMaxBurstFrames) {
        // Drop oldest excess frames so latency stays bounded under jitter bursts.
        uint64_t keep = (kLDQ_RingTrimTargetFrames > frames) ? (kLDQ_RingTrimTargetFrames - frames) : 0;
        if (w > keep) {
            atomic_store_explicit(&gRingReadPos, w - keep, memory_order_release);
        }
    }
    for (uint32_t i = 0; i < frames; ++i) {
        gRingSamples[(w + i) & kLDQ_RingMask] = src[i];
    }
    atomic_store_explicit(&gRingWritePos, w + frames, memory_order_release);
}

static void RingPop(Float32* dst, uint32_t frames) {
    if (!dst || frames == 0) return;

    uint32_t gen = atomic_load_explicit(&gRingResetGen, memory_order_acquire);
    if (gen != gConsumerSeenGen) {
        gConsumerSeenGen = gen;
        gConsumerPrimed = false;
        gConsumerInUnderrun = true;
        gConsumerLastSample = 0.0f;
    }

    uint64_t r = atomic_load_explicit(&gRingReadPos, memory_order_relaxed);
    uint64_t w = atomic_load_explicit(&gRingWritePos, memory_order_acquire);
    if (r > w) {
        r = w;
        atomic_store_explicit(&gRingReadPos, r, memory_order_release);
    }
    uint64_t avail = w - r;

    if (!gConsumerPrimed) {
        if (avail < kLDQ_RingPrefillFrames) {
            memset(dst, 0, frames * sizeof(Float32));
            return;
        }
        gConsumerPrimed = true;
    }

    uint32_t take = (avail < frames) ? (uint32_t)avail : frames;
    if (take > 0) {
        for (uint32_t i = 0; i < take; ++i) {
            dst[i] = gRingSamples[(r + i) & kLDQ_RingMask];
        }
        atomic_store_explicit(&gRingReadPos, r + take, memory_order_release);

        if (gConsumerInUnderrun) {
            uint32_t fade = (take < kLDQ_FadeFrames) ? take : kLDQ_FadeFrames;
            for (uint32_t i = 0; i < fade; ++i) {
                Float32 gain = (Float32)(i + 1u) / (Float32)fade;
                dst[i] *= gain;
            }
            gConsumerInUnderrun = false;
        }
        gConsumerLastSample = dst[take - 1u];
    }

    if (take < frames) {
        uint32_t rem = frames - take;
        Float32* tail = dst + take;
        memset(tail, 0, rem * sizeof(Float32));
        if (!gConsumerInUnderrun && gConsumerLastSample != 0.0f) {
            uint32_t fade = (rem < kLDQ_FadeFrames) ? rem : kLDQ_FadeFrames;
            for (uint32_t i = 0; i < fade; ++i) {
                Float32 gain = 1.0f - ((Float32)(i + 1u) / (Float32)fade);
                tail[i] = gConsumerLastSample * gain;
            }
        }
        gConsumerLastSample = 0.0f;
        gConsumerInUnderrun = true;
        gConsumerPrimed = false;
    }
}

static AudioStreamBasicDescription MakeMonoFloatASBD(void) {
    AudioStreamBasicDescription d;
    memset(&d, 0, sizeof(d));
    d.mSampleRate       = kLDQ_SampleRate;
    d.mFormatID         = kAudioFormatLinearPCM;
    d.mFormatFlags      = kAudioFormatFlagIsFloat | kAudioFormatFlagsNativeEndian | kAudioFormatFlagIsPacked;
    d.mBytesPerPacket   = sizeof(Float32);
    d.mFramesPerPacket  = 1;
    d.mBytesPerFrame    = sizeof(Float32);
    d.mChannelsPerFrame = 1;
    d.mBitsPerChannel   = 32;
    return d;
}

static AudioStreamRangedDescription MakeMonoFloatRangedASBD(void) {
    AudioStreamRangedDescription rd;
    rd.mFormat = MakeMonoFloatASBD();
    rd.mSampleRateRange.mMinimum = kLDQ_SampleRate;
    rd.mSampleRateRange.mMaximum = kLDQ_SampleRate;
    return rd;
}

// Forward declarations
static HRESULT  LDQ_QueryInterface(void* inDriver, REFIID inUUID, LPVOID* outInterface);
static ULONG    LDQ_AddRef(void* inDriver);
static ULONG    LDQ_Release(void* inDriver);
static OSStatus LDQ_Initialize(AudioServerPlugInDriverRef inDriver, AudioServerPlugInHostRef inHost);
static OSStatus LDQ_CreateDevice(AudioServerPlugInDriverRef inDriver, CFDictionaryRef inDescription, const AudioServerPlugInClientInfo* inClientInfo, AudioObjectID* outDeviceObjectID);
static OSStatus LDQ_DestroyDevice(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID);
static OSStatus LDQ_AddDeviceClient(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, const AudioServerPlugInClientInfo* inClientInfo);
static OSStatus LDQ_RemoveDeviceClient(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, const AudioServerPlugInClientInfo* inClientInfo);
static OSStatus LDQ_PerformDeviceConfigurationChange(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt64 inChangeAction, void* inChangeInfo);
static OSStatus LDQ_AbortDeviceConfigurationChange(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt64 inChangeAction, void* inChangeInfo);
static Boolean  LDQ_HasProperty(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID, pid_t inClientProcessID, const AudioObjectPropertyAddress* inAddress);
static OSStatus LDQ_IsPropertySettable(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID, pid_t inClientProcessID, const AudioObjectPropertyAddress* inAddress, Boolean* outIsSettable);
static OSStatus LDQ_GetPropertyDataSize(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID, pid_t inClientProcessID, const AudioObjectPropertyAddress* inAddress, UInt32 inQualifierDataSize, const void* inQualifierData, UInt32* outDataSize);
static OSStatus LDQ_GetPropertyData(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID, pid_t inClientProcessID, const AudioObjectPropertyAddress* inAddress, UInt32 inQualifierDataSize, const void* inQualifierData, UInt32 inDataSize, UInt32* outDataSize, void* outData);
static OSStatus LDQ_SetPropertyData(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID, pid_t inClientProcessID, const AudioObjectPropertyAddress* inAddress, UInt32 inQualifierDataSize, const void* inQualifierData, UInt32 inDataSize, const void* inData);
static OSStatus LDQ_StartIO(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID);
static OSStatus LDQ_StopIO(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID);
static OSStatus LDQ_GetZeroTimeStamp(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID, Float64* outSampleTime, UInt64* outHostTime, UInt64* outSeed);
static OSStatus LDQ_WillDoIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID, UInt32 inOperationID, Boolean* outWillDo, Boolean* outWillDoInPlace);
static OSStatus LDQ_BeginIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID, UInt32 inOperationID, UInt32 inIOBufferFrameSize, const AudioServerPlugInIOCycleInfo* inIOCycleInfo);
static OSStatus LDQ_DoIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, AudioObjectID inStreamObjectID, UInt32 inClientID, UInt32 inOperationID, UInt32 inIOBufferFrameSize, const AudioServerPlugInIOCycleInfo* inIOCycleInfo, void* ioMainBuffer, void* ioSecondaryBuffer);
static OSStatus LDQ_EndIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID, UInt32 inOperationID, UInt32 inIOBufferFrameSize, const AudioServerPlugInIOCycleInfo* inIOCycleInfo);

static AudioServerPlugInDriverInterface gDriverInterface = {
    NULL,
    LDQ_QueryInterface,
    LDQ_AddRef,
    LDQ_Release,
    LDQ_Initialize,
    LDQ_CreateDevice,
    LDQ_DestroyDevice,
    LDQ_AddDeviceClient,
    LDQ_RemoveDeviceClient,
    LDQ_PerformDeviceConfigurationChange,
    LDQ_AbortDeviceConfigurationChange,
    LDQ_HasProperty,
    LDQ_IsPropertySettable,
    LDQ_GetPropertyDataSize,
    LDQ_GetPropertyData,
    LDQ_SetPropertyData,
    LDQ_StartIO,
    LDQ_StopIO,
    LDQ_GetZeroTimeStamp,
    LDQ_WillDoIOOperation,
    LDQ_BeginIOOperation,
    LDQ_DoIOOperation,
    LDQ_EndIOOperation,
};

static AudioServerPlugInDriverInterface* gDriverInterfacePtr = &gDriverInterface;
static AudioServerPlugInDriverRef gDriverRef = &gDriverInterfacePtr;

__attribute__((visibility("default")))
void* LDQRemoteAudio_Create(CFAllocatorRef inAllocator, CFUUIDRef inRequestedTypeUUID) {
    (void)inAllocator;
    if (CFEqual(inRequestedTypeUUID, kAudioServerPlugInTypeUUID)) {
        LDQ_AddRef(gDriverRef);
        return gDriverRef;
    }
    return NULL;
}

static HRESULT LDQ_QueryInterface(void* inDriver, REFIID inUUID, LPVOID* outInterface) {
    if (!outInterface || inDriver != gDriverRef) return kAudioHardwareBadObjectError;
    CFUUIDRef req = CFUUIDCreateFromUUIDBytes(NULL, inUUID);
    if (!req) {
        *outInterface = NULL;
        return E_NOINTERFACE;
    }
    Boolean match = CFEqual(req, IUnknownUUID) || CFEqual(req, kAudioServerPlugInDriverInterfaceUUID);
    CFRelease(req);
    if (match) {
        LDQ_AddRef(inDriver);
        *outInterface = gDriverRef;
        return kAudioHardwareNoError;
    }
    *outInterface = NULL;
    return E_NOINTERFACE;
}

static ULONG LDQ_AddRef(void* inDriver) {
    (void)inDriver;
    return atomic_fetch_add(&gRefCount, 1u) + 1u;
}

static ULONG LDQ_Release(void* inDriver) {
    (void)inDriver;
    uint32_t prev = atomic_fetch_sub(&gRefCount, 1u);
    return prev > 0 ? prev - 1u : 0u;
}

static OSStatus LDQ_Initialize(AudioServerPlugInDriverRef inDriver, AudioServerPlugInHostRef inHost) {
    (void)inDriver;
    gHost = inHost;
    struct mach_timebase_info tb;
    mach_timebase_info(&tb);
    Float64 freq = ((Float64)tb.denom / (Float64)tb.numer) * 1000000000.0;
    gHostTicksPerFrame = freq / kLDQ_SampleRate;
    RingReset();
    return kAudioHardwareNoError;
}

static OSStatus LDQ_CreateDevice(AudioServerPlugInDriverRef d, CFDictionaryRef desc, const AudioServerPlugInClientInfo* ci, AudioObjectID* out) {
    (void)d; (void)desc; (void)ci; (void)out;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus LDQ_DestroyDevice(AudioServerPlugInDriverRef d, AudioObjectID oid) {
    (void)d; (void)oid;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus LDQ_AddDeviceClient(AudioServerPlugInDriverRef d, AudioObjectID oid, const AudioServerPlugInClientInfo* ci) {
    (void)d; (void)oid; (void)ci;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_RemoveDeviceClient(AudioServerPlugInDriverRef d, AudioObjectID oid, const AudioServerPlugInClientInfo* ci) {
    (void)d; (void)oid; (void)ci;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_PerformDeviceConfigurationChange(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt64 act, void* info) {
    (void)d; (void)oid; (void)act; (void)info;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_AbortDeviceConfigurationChange(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt64 act, void* info) {
    (void)d; (void)oid; (void)act; (void)info;
    return kAudioHardwareNoError;
}

static Boolean IsDeviceObject(AudioObjectID oid) {
    return oid == kObjectID_MicDevice || oid == kObjectID_FeedDevice;
}

static Boolean IsStreamObject(AudioObjectID oid) {
    return oid == kObjectID_MicInputStream || oid == kObjectID_FeedOutputStream;
}

static Boolean LDQ_HasProperty(AudioServerPlugInDriverRef d, AudioObjectID oid, pid_t pid, const AudioObjectPropertyAddress* addr) {
    (void)d; (void)pid;
    if (!addr) return false;
    AudioObjectPropertySelector sel = addr->mSelector;
    AudioObjectPropertyScope scope = addr->mScope;

    if (oid == kObjectID_PlugIn) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioObjectPropertyManufacturer:
            case kAudioObjectPropertyOwnedObjects:
            case kAudioPlugInPropertyBoxList:
            case kAudioPlugInPropertyTranslateUIDToBox:
            case kAudioPlugInPropertyDeviceList:
            case kAudioPlugInPropertyTranslateUIDToDevice:
            case kAudioPlugInPropertyResourceBundle:
            case kAudioObjectPropertyCustomPropertyInfoList:
            case kLDQ_DriverStatusSelector:
                return true;
            default:
                return false;
        }
    }
    if (oid == kObjectID_Box) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioObjectPropertyName:
            case kAudioObjectPropertyManufacturer:
            case kAudioBoxPropertyBoxUID:
            case kAudioBoxPropertyTransportType:
            case kAudioBoxPropertyHasAudio:
            case kAudioBoxPropertyHasVideo:
            case kAudioBoxPropertyHasMIDI:
            case kAudioBoxPropertyIsProtected:
            case kAudioBoxPropertyAcquired:
            case kAudioBoxPropertyDeviceList:
                return true;
            default:
                return false;
        }
    }
    if (IsDeviceObject(oid)) {
        Boolean isMic = (oid == kObjectID_MicDevice);
        AudioObjectPropertyScope devScope = isMic ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioObjectPropertyName:
            case kAudioObjectPropertyManufacturer:
            case kAudioObjectPropertyOwnedObjects:
            case kAudioDevicePropertyDeviceUID:
            case kAudioDevicePropertyModelUID:
            case kAudioDevicePropertyTransportType:
            case kAudioDevicePropertyRelatedDevices:
            case kAudioDevicePropertyClockDomain:
            case kAudioDevicePropertyDeviceIsAlive:
            case kAudioDevicePropertyDeviceIsRunning:
            case kAudioDevicePropertyDeviceCanBeDefaultDevice:
            case kAudioDevicePropertyDeviceCanBeDefaultSystemDevice:
            case kAudioDevicePropertyLatency:
            case kAudioDevicePropertyStreams:
            case kAudioObjectPropertyControlList:
            case kAudioDevicePropertySafetyOffset:
            case kAudioDevicePropertyNominalSampleRate:
            case kAudioDevicePropertyAvailableNominalSampleRates:
            case kAudioDevicePropertyIsHidden:
            case kAudioDevicePropertyZeroTimeStampPeriod:
                return true;
            case kAudioDevicePropertyPreferredChannelsForStereo:
            case kAudioDevicePropertyPreferredChannelLayout:
                return (scope == devScope || scope == kAudioObjectPropertyScopeGlobal);
            default:
                return false;
        }
    }
    if (IsStreamObject(oid)) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioStreamPropertyIsActive:
            case kAudioStreamPropertyDirection:
            case kAudioStreamPropertyTerminalType:
            case kAudioStreamPropertyStartingChannel:
            case kAudioStreamPropertyLatency:
            case kAudioStreamPropertyVirtualFormat:
            case kAudioStreamPropertyPhysicalFormat:
            case kAudioStreamPropertyAvailableVirtualFormats:
            case kAudioStreamPropertyAvailablePhysicalFormats:
                return true;
            default:
                return false;
        }
    }
    return false;
}

static OSStatus LDQ_IsPropertySettable(AudioServerPlugInDriverRef d, AudioObjectID oid, pid_t pid, const AudioObjectPropertyAddress* addr, Boolean* outSettable) {
    (void)d; (void)oid; (void)pid; (void)addr;
    if (!outSettable) return kAudioHardwareIllegalOperationError;
    *outSettable = false;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_GetPropertyDataSize(AudioServerPlugInDriverRef d, AudioObjectID oid, pid_t pid, const AudioObjectPropertyAddress* addr, UInt32 qSize, const void* qData, UInt32* outSize) {
    (void)d; (void)pid; (void)qSize; (void)qData;
    if (!addr || !outSize) return kAudioHardwareIllegalOperationError;
    AudioObjectPropertySelector sel = addr->mSelector;
    AudioObjectPropertyScope scope = addr->mScope;

    if (oid == kObjectID_PlugIn) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioPlugInPropertyTranslateUIDToBox:
            case kAudioPlugInPropertyTranslateUIDToDevice:
                *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyManufacturer:
            case kAudioPlugInPropertyResourceBundle:
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwnedObjects:
                *outSize = 3u * sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioPlugInPropertyBoxList:
                *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioPlugInPropertyDeviceList:
                *outSize = 2u * sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyCustomPropertyInfoList:
                *outSize = sizeof(AudioServerPlugInCustomPropertyInfo); return kAudioHardwareNoError;
            case kLDQ_DriverStatusSelector:
                *outSize = sizeof(CFDataRef); return kAudioHardwareNoError;
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (oid == kObjectID_Box) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioBoxPropertyTransportType:
            case kAudioBoxPropertyHasAudio:
            case kAudioBoxPropertyHasVideo:
            case kAudioBoxPropertyHasMIDI:
            case kAudioBoxPropertyIsProtected:
            case kAudioBoxPropertyAcquired:
                *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioObjectPropertyName:
            case kAudioObjectPropertyManufacturer:
            case kAudioBoxPropertyBoxUID:
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioBoxPropertyDeviceList:
                *outSize = 2u * sizeof(AudioObjectID); return kAudioHardwareNoError;
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (IsDeviceObject(oid)) {
        Boolean isMic = (oid == kObjectID_MicDevice);
        AudioObjectPropertyScope devScope = isMic ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioDevicePropertyTransportType:
            case kAudioDevicePropertyClockDomain:
            case kAudioDevicePropertyDeviceIsAlive:
            case kAudioDevicePropertyDeviceIsRunning:
            case kAudioDevicePropertyDeviceCanBeDefaultDevice:
            case kAudioDevicePropertyDeviceCanBeDefaultSystemDevice:
            case kAudioDevicePropertyLatency:
            case kAudioDevicePropertySafetyOffset:
            case kAudioDevicePropertyIsHidden:
            case kAudioDevicePropertyZeroTimeStampPeriod:
                *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioObjectPropertyName:
            case kAudioObjectPropertyManufacturer:
            case kAudioDevicePropertyDeviceUID:
            case kAudioDevicePropertyModelUID:
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioDevicePropertyRelatedDevices:
                *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwnedObjects:
            case kAudioDevicePropertyStreams:
                *outSize = (scope == kAudioObjectPropertyScopeGlobal || scope == devScope) ? sizeof(AudioObjectID) : 0u;
                return kAudioHardwareNoError;
            case kAudioObjectPropertyControlList:
                *outSize = 0u; return kAudioHardwareNoError;
            case kAudioDevicePropertyNominalSampleRate:
                *outSize = sizeof(Float64); return kAudioHardwareNoError;
            case kAudioDevicePropertyAvailableNominalSampleRates:
                *outSize = sizeof(AudioValueRange); return kAudioHardwareNoError;
            case kAudioDevicePropertyPreferredChannelsForStereo:
                *outSize = 2u * sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyPreferredChannelLayout:
                *outSize = (UInt32)(offsetof(AudioChannelLayout, mChannelDescriptions) + sizeof(AudioChannelDescription));
                return kAudioHardwareNoError;
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (IsStreamObject(oid)) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
            case kAudioObjectPropertyClass:
            case kAudioObjectPropertyOwner:
            case kAudioStreamPropertyIsActive:
            case kAudioStreamPropertyDirection:
            case kAudioStreamPropertyTerminalType:
            case kAudioStreamPropertyStartingChannel:
            case kAudioStreamPropertyLatency:
                *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyVirtualFormat:
            case kAudioStreamPropertyPhysicalFormat:
                *outSize = sizeof(AudioStreamBasicDescription); return kAudioHardwareNoError;
            case kAudioStreamPropertyAvailableVirtualFormats:
            case kAudioStreamPropertyAvailablePhysicalFormats:
                *outSize = sizeof(AudioStreamRangedDescription); return kAudioHardwareNoError;
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    return kAudioHardwareBadObjectError;
}

static OSStatus LDQ_GetPropertyData(AudioServerPlugInDriverRef d, AudioObjectID oid, pid_t pid, const AudioObjectPropertyAddress* addr, UInt32 qSize, const void* qData, UInt32 inSize, UInt32* outSize, void* outData) {
    (void)d; (void)pid;
    if (!addr || !outSize || !outData) return kAudioHardwareIllegalOperationError;
    AudioObjectPropertySelector sel = addr->mSelector;
    AudioObjectPropertyScope scope = addr->mScope;

    if (oid == kObjectID_PlugIn) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioObjectClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioPlugInClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwner:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = kAudioObjectUnknown; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyManufacturer:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR("LDQ Remote"); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioPlugInPropertyResourceBundle:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR(""); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwnedObjects: {
                AudioObjectID objs[3] = { kObjectID_Box, kObjectID_MicDevice, kObjectID_FeedDevice };
                UInt32 n = inSize / sizeof(AudioObjectID);
                if (n > 3u) n = 3u;
                memcpy(outData, objs, n * sizeof(AudioObjectID));
                *outSize = n * sizeof(AudioObjectID);
                return kAudioHardwareNoError;
            }
            case kAudioPlugInPropertyBoxList:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = kObjectID_Box; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioPlugInPropertyTranslateUIDToBox: {
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                AudioObjectID res = kAudioObjectUnknown;
                if (qSize == sizeof(CFStringRef) && qData && *(const CFStringRef*)qData) {
                    if (CFEqual(*(const CFStringRef*)qData, CFSTR(kLDQ_BoxUID))) res = kObjectID_Box;
                }
                *(AudioObjectID*)outData = res; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            }
            case kAudioPlugInPropertyDeviceList: {
                AudioObjectID devs[2] = { kObjectID_MicDevice, kObjectID_FeedDevice };
                UInt32 n = inSize / sizeof(AudioObjectID);
                if (n > 2u) n = 2u;
                memcpy(outData, devs, n * sizeof(AudioObjectID));
                *outSize = n * sizeof(AudioObjectID);
                return kAudioHardwareNoError;
            }
            case kAudioPlugInPropertyTranslateUIDToDevice: {
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                AudioObjectID res = kAudioObjectUnknown;
                if (qSize == sizeof(CFStringRef) && qData && *(const CFStringRef*)qData) {
                    CFStringRef u = *(const CFStringRef*)qData;
                    if (CFEqual(u, CFSTR(kLDQ_MicDeviceUID))) res = kObjectID_MicDevice;
                    else if (CFEqual(u, CFSTR(kLDQ_FeedDeviceUID))) res = kObjectID_FeedDevice;
                }
                *(AudioObjectID*)outData = res; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            }
            case kAudioObjectPropertyCustomPropertyInfoList: {
                AudioServerPlugInCustomPropertyInfo ci = {
                    kLDQ_DriverStatusSelector,
                    kAudioServerPlugInCustomPropertyDataTypeCFPropertyList,
                    kAudioServerPlugInCustomPropertyDataTypeNone
                };
                if (inSize >= sizeof(ci)) {
                    memcpy(outData, &ci, sizeof(ci));
                    *outSize = sizeof(ci);
                } else {
                    *outSize = 0u;
                }
                return kAudioHardwareNoError;
            }
            case kLDQ_DriverStatusSelector: {
                if (inSize < sizeof(CFDataRef)) return kAudioHardwareBadPropertySizeError;
                UInt32 telemetry[7] = {
                    kLDQ_DriverTelemetryVersion,
                    atomic_load_explicit(&gStatWriteCalls, memory_order_relaxed),
                    atomic_load_explicit(&gStatWriteFrames, memory_order_relaxed),
                    atomic_load_explicit(&gStatWritePeakMilli, memory_order_relaxed),
                    atomic_load_explicit(&gStatReadCalls, memory_order_relaxed),
                    atomic_load_explicit(&gStatReadFrames, memory_order_relaxed),
                    atomic_load_explicit(&gStatReadPeakMilli, memory_order_relaxed),
                };
                CFDataRef dref = CFDataCreate(NULL, (const UInt8*)telemetry, sizeof(telemetry));
                *(CFDataRef*)outData = dref;
                *outSize = sizeof(CFDataRef);
                return kAudioHardwareNoError;
            }
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (oid == kObjectID_Box) {
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioObjectClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioBoxClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwner:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = kObjectID_PlugIn; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyName:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR("LDQ Remote Audio"); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioObjectPropertyManufacturer:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR("LDQ Remote"); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioBoxPropertyBoxUID:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR(kLDQ_BoxUID); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioBoxPropertyTransportType:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = kAudioDeviceTransportTypeVirtual; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioBoxPropertyHasAudio:
            case kAudioBoxPropertyAcquired:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioBoxPropertyHasVideo:
            case kAudioBoxPropertyHasMIDI:
            case kAudioBoxPropertyIsProtected:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 0u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioBoxPropertyDeviceList: {
                AudioObjectID devs[2] = { kObjectID_MicDevice, kObjectID_FeedDevice };
                UInt32 n = inSize / sizeof(AudioObjectID);
                if (n > 2u) n = 2u;
                memcpy(outData, devs, n * sizeof(AudioObjectID));
                *outSize = n * sizeof(AudioObjectID);
                return kAudioHardwareNoError;
            }
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (IsDeviceObject(oid)) {
        Boolean isMic = (oid == kObjectID_MicDevice);
        AudioObjectPropertyScope devScope = isMic ? kAudioObjectPropertyScopeInput : kAudioObjectPropertyScopeOutput;
        AudioObjectID streamID = isMic ? kObjectID_MicInputStream : kObjectID_FeedOutputStream;
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioObjectClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioDeviceClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwner:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = kObjectID_PlugIn; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioObjectPropertyName:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = isMic ? CFSTR("LDQ Remote Microphone") : CFSTR("LDQ Remote Microphone Feed");
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioObjectPropertyManufacturer:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = CFSTR("LDQ Remote"); *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioDevicePropertyDeviceUID:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = isMic ? CFSTR(kLDQ_MicDeviceUID) : CFSTR(kLDQ_FeedDeviceUID);
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioDevicePropertyModelUID:
                if (inSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
                *(CFStringRef*)outData = isMic ? CFSTR("com.ldq.remote.audio.model.mic") : CFSTR("com.ldq.remote.audio.model.feed");
                *outSize = sizeof(CFStringRef); return kAudioHardwareNoError;
            case kAudioDevicePropertyTransportType:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = kAudioDeviceTransportTypeVirtual; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyRelatedDevices:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = oid; *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioDevicePropertyClockDomain:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyDeviceIsAlive:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyDeviceIsRunning: {
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                os_unfair_lock_lock(&gStateLock);
                UInt32 running = isMic ? (gMicIOClients > 0u ? 1u : 0u) : (gFeedIOClients > 0u ? 1u : 0u);
                os_unfair_lock_unlock(&gStateLock);
                *(UInt32*)outData = running; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            }
            case kAudioDevicePropertyDeviceCanBeDefaultDevice:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = (isMic && (scope == kAudioObjectPropertyScopeInput || scope == kAudioObjectPropertyScopeGlobal)) ? 1u : 0u;
                *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyDeviceCanBeDefaultSystemDevice:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 0u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyLatency:
            case kAudioDevicePropertySafetyOffset:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 0u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwnedObjects:
            case kAudioDevicePropertyStreams:
                if ((scope == kAudioObjectPropertyScopeGlobal || scope == devScope) && inSize >= sizeof(AudioObjectID)) {
                    *(AudioObjectID*)outData = streamID;
                    *outSize = sizeof(AudioObjectID);
                } else {
                    *outSize = 0u;
                }
                return kAudioHardwareNoError;
            case kAudioObjectPropertyControlList:
                *outSize = 0u; return kAudioHardwareNoError;
            case kAudioDevicePropertyNominalSampleRate:
                if (inSize < sizeof(Float64)) return kAudioHardwareBadPropertySizeError;
                *(Float64*)outData = kLDQ_SampleRate; *outSize = sizeof(Float64); return kAudioHardwareNoError;
            case kAudioDevicePropertyAvailableNominalSampleRates: {
                if (inSize < sizeof(AudioValueRange)) return kAudioHardwareBadPropertySizeError;
                AudioValueRange r = { kLDQ_SampleRate, kLDQ_SampleRate };
                *(AudioValueRange*)outData = r; *outSize = sizeof(AudioValueRange); return kAudioHardwareNoError;
            }
            case kAudioDevicePropertyIsHidden:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = isMic ? 0u : 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyZeroTimeStampPeriod:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = kLDQ_ZeroTimeStampPeriod; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioDevicePropertyPreferredChannelsForStereo: {
                if (inSize < 2u * sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                UInt32 ch[2] = { 1u, 1u };
                memcpy(outData, ch, sizeof(ch)); *outSize = sizeof(ch); return kAudioHardwareNoError;
            }
            case kAudioDevicePropertyPreferredChannelLayout: {
                UInt32 req = (UInt32)(offsetof(AudioChannelLayout, mChannelDescriptions) + sizeof(AudioChannelDescription));
                if (inSize < req) return kAudioHardwareBadPropertySizeError;
                AudioChannelLayout* l = (AudioChannelLayout*)outData;
                memset(l, 0, req);
                l->mChannelLayoutTag = kAudioChannelLayoutTag_UseChannelDescriptions;
                l->mNumberChannelDescriptions = 1u;
                l->mChannelDescriptions[0].mChannelLabel = kAudioChannelLabel_Mono;
                *outSize = req;
                return kAudioHardwareNoError;
            }
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    if (IsStreamObject(oid)) {
        Boolean isIn = (oid == kObjectID_MicInputStream);
        switch (sel) {
            case kAudioObjectPropertyBaseClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioObjectClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyClass:
                if (inSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
                *(AudioClassID*)outData = kAudioStreamClassID; *outSize = sizeof(AudioClassID); return kAudioHardwareNoError;
            case kAudioObjectPropertyOwner:
                if (inSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
                *(AudioObjectID*)outData = isIn ? kObjectID_MicDevice : kObjectID_FeedDevice;
                *outSize = sizeof(AudioObjectID); return kAudioHardwareNoError;
            case kAudioStreamPropertyIsActive:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyDirection:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = isIn ? 1u : 0u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyTerminalType:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = isIn ? kAudioStreamTerminalTypeMicrophone : kAudioStreamTerminalTypeLine;
                *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyStartingChannel:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 1u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyLatency:
                if (inSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
                *(UInt32*)outData = 0u; *outSize = sizeof(UInt32); return kAudioHardwareNoError;
            case kAudioStreamPropertyVirtualFormat:
            case kAudioStreamPropertyPhysicalFormat:
                if (inSize < sizeof(AudioStreamBasicDescription)) return kAudioHardwareBadPropertySizeError;
                *(AudioStreamBasicDescription*)outData = MakeMonoFloatASBD();
                *outSize = sizeof(AudioStreamBasicDescription); return kAudioHardwareNoError;
            case kAudioStreamPropertyAvailableVirtualFormats:
            case kAudioStreamPropertyAvailablePhysicalFormats:
                if (inSize < sizeof(AudioStreamRangedDescription)) return kAudioHardwareBadPropertySizeError;
                *(AudioStreamRangedDescription*)outData = MakeMonoFloatRangedASBD();
                *outSize = sizeof(AudioStreamRangedDescription); return kAudioHardwareNoError;
            default:
                return kAudioHardwareUnknownPropertyError;
        }
    }
    return kAudioHardwareBadObjectError;
}

static OSStatus LDQ_SetPropertyData(AudioServerPlugInDriverRef d, AudioObjectID oid, pid_t pid, const AudioObjectPropertyAddress* addr, UInt32 qSize, const void* qData, UInt32 inSize, const void* inData) {
    (void)d; (void)oid; (void)pid; (void)addr; (void)qSize; (void)qData; (void)inSize; (void)inData;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus LDQ_StartIO(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid) {
    (void)d; (void)cid;
    os_unfair_lock_lock(&gStateLock);
    if (oid == kObjectID_MicDevice) {
        if (gMicIOClients == 0u) {
            gMicAnchorHostTime = mach_absolute_time();
        }
        gMicIOClients++;
    } else if (oid == kObjectID_FeedDevice) {
        if (gFeedIOClients == 0u) {
            gFeedAnchorHostTime = mach_absolute_time();
            RingReset();
        }
        gFeedIOClients++;
    } else {
        os_unfair_lock_unlock(&gStateLock);
        return kAudioHardwareBadObjectError;
    }
    os_unfair_lock_unlock(&gStateLock);
    return kAudioHardwareNoError;
}

static OSStatus LDQ_StopIO(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid) {
    (void)d; (void)cid;
    os_unfair_lock_lock(&gStateLock);
    if (oid == kObjectID_MicDevice) {
        if (gMicIOClients > 0u) gMicIOClients--;
    } else if (oid == kObjectID_FeedDevice) {
        if (gFeedIOClients > 0u) {
            gFeedIOClients--;
            if (gFeedIOClients == 0u) {
                RingReset();
            }
        }
    }
    os_unfair_lock_unlock(&gStateLock);
    return kAudioHardwareNoError;
}

static OSStatus LDQ_GetZeroTimeStamp(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid, Float64* outSampleTime, UInt64* outHostTime, UInt64* outSeed) {
    (void)d; (void)cid;
    uint64_t now = mach_absolute_time();
    Float64 ticksPerPeriod = gHostTicksPerFrame * (Float64)kLDQ_ZeroTimeStampPeriod;
    uint64_t anchor = (oid == kObjectID_MicDevice) ? gMicAnchorHostTime : gFeedAnchorHostTime;
    uint64_t elapsed = (now >= anchor) ? (now - anchor) : 0u;
    uint64_t periods = (uint64_t)((Float64)elapsed / ticksPerPeriod);
    *outHostTime = anchor + (uint64_t)((Float64)periods * ticksPerPeriod);
    *outSampleTime = (Float64)(periods * kLDQ_ZeroTimeStampPeriod);
    *outSeed = 1u;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_WillDoIOOperation(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid, UInt32 opID, Boolean* outWillDo, Boolean* outWillDoInPlace) {
    (void)d; (void)cid;
    Boolean will = false;
    if (oid == kObjectID_MicDevice && opID == kAudioServerPlugInIOOperationReadInput) {
        will = true;
    } else if (oid == kObjectID_FeedDevice && opID == kAudioServerPlugInIOOperationWriteMix) {
        will = true;
    }
    if (outWillDo) *outWillDo = will;
    if (outWillDoInPlace) *outWillDoInPlace = true;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_BeginIOOperation(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid, UInt32 opID, UInt32 nFrames, const AudioServerPlugInIOCycleInfo* info) {
    (void)d; (void)oid; (void)cid; (void)opID; (void)nFrames; (void)info;
    return kAudioHardwareNoError;
}

static OSStatus LDQ_DoIOOperation(AudioServerPlugInDriverRef d, AudioObjectID oid, AudioObjectID sid, UInt32 cid, UInt32 opID, UInt32 nFrames, const AudioServerPlugInIOCycleInfo* info, void* ioMainBuffer, void* ioSecondaryBuffer) {
    (void)d; (void)sid; (void)cid; (void)info; (void)ioSecondaryBuffer;
    if (!ioMainBuffer || nFrames == 0u) return kAudioHardwareNoError;

    if (oid == kObjectID_FeedDevice && opID == kAudioServerPlugInIOOperationWriteMix) {
        const Float32* src = (const Float32*)ioMainBuffer;
        Float32 peak = 0.0f;
        for (uint32_t i = 0; i < nFrames; ++i) {
            Float32 a = src[i] < 0.0f ? -src[i] : src[i];
            if (a > peak) peak = a;
        }
        uint32_t peakMilli = (uint32_t)(peak * 1000.0f);
        atomic_fetch_add_explicit(&gStatWriteCalls, 1u, memory_order_relaxed);
        atomic_fetch_add_explicit(&gStatWriteFrames, nFrames, memory_order_relaxed);
        uint32_t prev = atomic_load_explicit(&gStatWritePeakMilli, memory_order_relaxed);
        if (peakMilli > prev) {
            atomic_store_explicit(&gStatWritePeakMilli, peakMilli, memory_order_relaxed);
        }
        RingPush(src, nFrames);
    } else if (oid == kObjectID_MicDevice && opID == kAudioServerPlugInIOOperationReadInput) {
        Float32* dst = (Float32*)ioMainBuffer;
        RingPop(dst, nFrames);
        Float32 peak = 0.0f;
        for (uint32_t i = 0; i < nFrames; ++i) {
            Float32 a = dst[i] < 0.0f ? -dst[i] : dst[i];
            if (a > peak) peak = a;
        }
        uint32_t peakMilli = (uint32_t)(peak * 1000.0f);
        atomic_fetch_add_explicit(&gStatReadCalls, 1u, memory_order_relaxed);
        atomic_fetch_add_explicit(&gStatReadFrames, nFrames, memory_order_relaxed);
        uint32_t prev = atomic_load_explicit(&gStatReadPeakMilli, memory_order_relaxed);
        if (peakMilli > prev) {
            atomic_store_explicit(&gStatReadPeakMilli, peakMilli, memory_order_relaxed);
        }
    }
    return kAudioHardwareNoError;
}

static OSStatus LDQ_EndIOOperation(AudioServerPlugInDriverRef d, AudioObjectID oid, UInt32 cid, UInt32 opID, UInt32 nFrames, const AudioServerPlugInIOCycleInfo* info) {
    (void)d; (void)oid; (void)cid; (void)opID; (void)nFrames; (void)info;
    return kAudioHardwareNoError;
}
