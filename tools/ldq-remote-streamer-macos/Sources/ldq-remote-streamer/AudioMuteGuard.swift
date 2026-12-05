import CoreAudio
import Foundation
import LdqStreamerCore

final class HostAudioMuteGuard {
    private static let sharedLock = NSLock()

    private let lock = NSLock()
    private var desiredMuted = false
    private var savedEntries: [AudioMuteBackupEntry] = []

    static func backupFileURL() -> URL {
        let fm = FileManager.default
        if let appSupport = fm.urls(for: .applicationSupportDirectory, in: .userDomainMask).first {
            let dir = appSupport.appendingPathComponent("ldq-remote", isDirectory: true)
            return dir.appendingPathComponent("audio_mute_backup.json", isDirectory: false)
        }
        return URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            .appendingPathComponent("ldq-remote-audio-mute-backup.json", isDirectory: false)
    }

    @discardableResult
    static func restoreBackupIfPresent() -> Bool {
        sharedLock.lock()
        defer { sharedLock.unlock() }

        let url = backupFileURL()
        guard let data = try? Data(contentsOf: url) else {
            return false
        }
        guard let record = try? AudioMuteBackupRecord.decodeJSON(data) else {
            try? FileManager.default.removeItem(at: url)
            return false
        }

        let liveByUID = currentOutputDevicesByUID()
        let liveIDs = Set(currentAllAudioDeviceIDs())
        var restoredCount = 0

        for entry in record.entries {
            guard let targetID = resolveLiveDeviceID(entry: entry, liveByUID: liveByUID, liveIDs: liveIDs) else {
                continue
            }
            if restoreDeviceEntry(entry, deviceID: targetID) {
                restoredCount += 1
            }
        }

        try? FileManager.default.removeItem(at: url)
        if !record.entries.isEmpty {
            fputs("[audio-mute] recovered stale backup: restored \(restoredCount)/\(record.entries.count) endpoint(s)\n", stdout)
            fflush(stdout)
        }
        return restoredCount > 0
    }

    func setMutedForRemote(_ enable: Bool) {
        lock.lock()
        if enable == desiredMuted {
            let shouldSync = desiredMuted
            lock.unlock()
            if shouldSync {
                syncActiveEndpoints()
            }
            return
        }
        desiredMuted = enable
        lock.unlock()

        if enable {
            syncActiveEndpoints()
        } else {
            restoreAll()
        }
    }

    func syncActiveEndpoints() {
        lock.lock()
        guard desiredMuted else {
            lock.unlock()
            return
        }
        let currentEntries = savedEntries
        lock.unlock()

        let activeDevices = Self.defaultOutputDeviceIDs()
        guard !activeDevices.isEmpty else {
            return
        }

        Self.sharedLock.lock()
        defer { Self.sharedLock.unlock() }

        var pendingPlans: [(deviceID: AudioDeviceID, entry: AudioMuteBackupEntry)] = []
        var mergedEntries = currentEntries

        for devID in activeDevices {
            guard Self.shouldManageAudioDevice(devID) else {
                continue
            }
            let uid = Self.deviceUID(devID) ?? ""
            let alreadyBackedUp = mergedEntries.contains { existing in
                if !existing.deviceUID.isEmpty && !uid.isEmpty {
                    return existing.deviceUID == uid
                }
                return existing.deviceID != 0 && existing.deviceID == devID
            }
            if alreadyBackedUp {
                continue
            }
            guard let planned = Self.planMuteBackup(deviceID: devID, deviceUID: uid) else {
                continue
            }
            mergedEntries = AudioMutePolicy.mergeBackupEntries(existing: mergedEntries, adding: planned)
            pendingPlans.append((deviceID: devID, entry: planned))
        }

        guard !pendingPlans.isEmpty else {
            return
        }

        // Crash-safe ordering: persist pre-mute state atomically before touching hardware mute properties.
        if !Self.persistBackup(entries: mergedEntries) {
            fputs("[audio-mute] ⚠️ failed to write audio_mute_backup.json before muting; proceeding with in-memory restore only\n", stderr)
            fflush(stderr)
        }

        var succeededEntries: [AudioMuteBackupEntry] = currentEntries
        var anyHardwareApplied = false
        for plan in pendingPlans {
            if Self.applyMuteEntry(plan.entry, deviceID: plan.deviceID) {
                succeededEntries = AudioMutePolicy.mergeBackupEntries(existing: succeededEntries, adding: plan.entry)
                anyHardwareApplied = true
                fputs("[audio-mute] muted host output device id=\(plan.deviceID) uid=\(plan.entry.deviceUID) kind=\(plan.entry.kind.rawValue)\n", stdout)
                fflush(stdout)
            }
        }

        if !anyHardwareApplied {
            if currentEntries.isEmpty {
                Self.removeBackupFile()
            } else {
                _ = Self.persistBackup(entries: currentEntries)
            }
            return
        }

        if succeededEntries.count != mergedEntries.count {
            if succeededEntries.isEmpty {
                Self.removeBackupFile()
            } else {
                _ = Self.persistBackup(entries: succeededEntries)
            }
        }

        lock.lock()
        if desiredMuted {
            savedEntries = succeededEntries
        }
        lock.unlock()

        // If restoreAll() raced while we were applying, immediately undo what we just touched.
        lock.lock()
        let stillWantMuted = desiredMuted
        lock.unlock()
        if !stillWantMuted {
            restoreAll()
        }
    }

    func restoreAll() {
        lock.lock()
        desiredMuted = false
        let entries = savedEntries
        savedEntries = []
        lock.unlock()

        guard !entries.isEmpty else {
            return
        }

        Self.sharedLock.lock()
        defer { Self.sharedLock.unlock() }

        let liveByUID = Self.currentOutputDevicesByUID()
        let liveIDs = Set(Self.currentAllAudioDeviceIDs())
        for entry in entries {
            guard let targetID = Self.resolveLiveDeviceID(entry: entry, liveByUID: liveByUID, liveIDs: liveIDs) else {
                continue
            }
            if Self.restoreDeviceEntry(entry, deviceID: targetID) {
                fputs("[audio-mute] restored host output device id=\(targetID) uid=\(entry.deviceUID) kind=\(entry.kind.rawValue)\n", stdout)
                fflush(stdout)
            }
        }
        Self.removeBackupFile()
    }

    // MARK: - Persistence

    private static func persistBackup(entries: [AudioMuteBackupEntry]) -> Bool {
        guard !entries.isEmpty else {
            removeBackupFile()
            return true
        }
        let url = backupFileURL()
        do {
            try FileManager.default.createDirectory(
                at: url.deletingLastPathComponent(),
                withIntermediateDirectories: true
            )
            let record = AudioMuteBackupRecord(
                pid: getpid(),
                createdUnixMs: Int64(Date().timeIntervalSince1970 * 1000.0),
                entries: entries
            )
            let data = try record.encodePrettyJSON()
            try data.write(to: url, options: [.atomic])
            return true
        } catch {
            return false
        }
    }

    private static func removeBackupFile() {
        try? FileManager.default.removeItem(at: backupFileURL())
    }

    // MARK: - CoreAudio Helpers

    private static func defaultOutputDeviceIDs() -> [AudioDeviceID] {
        let selectors: [AudioObjectPropertySelector] = [
            kAudioHardwarePropertyDefaultOutputDevice,
            kAudioHardwarePropertyDefaultSystemOutputDevice,
        ]
        var seen = Set<AudioDeviceID>()
        var result: [AudioDeviceID] = []
        for sel in selectors {
            var addr = AudioObjectPropertyAddress(
                mSelector: sel,
                mScope: kAudioObjectPropertyScopeGlobal,
                mElement: kAudioObjectPropertyElementMain
            )
            var dev: AudioDeviceID = 0
            var size = UInt32(MemoryLayout<AudioDeviceID>.size)
            let status = AudioObjectGetPropertyData(
                AudioObjectID(kAudioObjectSystemObject),
                &addr,
                0,
                nil,
                &size,
                &dev
            )
            if status == noErr, dev != 0, dev != AudioDeviceID(kAudioDeviceUnknown), !seen.contains(dev) {
                seen.insert(dev)
                result.append(dev)
            }
        }
        return result
    }

    private static func currentAllAudioDeviceIDs() -> [AudioDeviceID] {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyDevices,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(
            AudioObjectID(kAudioObjectSystemObject),
            &addr,
            0,
            nil,
            &size
        ) == noErr, size > 0 else {
            return []
        }
        let count = Int(size) / MemoryLayout<AudioDeviceID>.size
        var ids = [AudioDeviceID](repeating: 0, count: count)
        guard AudioObjectGetPropertyData(
            AudioObjectID(kAudioObjectSystemObject),
            &addr,
            0,
            nil,
            &size,
            &ids
        ) == noErr else {
            return []
        }
        return ids
    }

    private static func currentOutputDevicesByUID() -> [String: AudioDeviceID] {
        var map: [String: AudioDeviceID] = [:]
        for dev in currentAllAudioDeviceIDs() where hasOutputStreams(dev) {
            if let uid = deviceUID(dev), !uid.isEmpty {
                map[uid] = dev
            }
        }
        return map
    }

    private static func resolveLiveDeviceID(
        entry: AudioMuteBackupEntry,
        liveByUID: [String: AudioDeviceID],
        liveIDs: Set<AudioDeviceID>
    ) -> AudioDeviceID? {
        if !entry.deviceUID.isEmpty, let matched = liveByUID[entry.deviceUID] {
            return matched
        }
        if entry.deviceID != 0, liveIDs.contains(entry.deviceID) {
            if entry.deviceUID.isEmpty || deviceUID(entry.deviceID) == entry.deviceUID {
                return entry.deviceID
            }
        }
        return nil
    }

    private static func shouldManageAudioDevice(_ dev: AudioDeviceID) -> Bool {
        let hasOut = hasOutputStreams(dev)
        let transport = deviceTransportType(dev) ?? 0
        return AudioMutePolicy.shouldManageDevice(
            hasOutputStreams: hasOut,
            transportType: transport
        )
    }

    private static func hasOutputStreams(_ dev: AudioDeviceID) -> Bool {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyStreamConfiguration,
            mScope: kAudioObjectPropertyScopeOutput,
            mElement: kAudioObjectPropertyElementMain
        )
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(dev, &addr, 0, nil, &size) == noErr, size > 0 else {
            return false
        }
        let raw = UnsafeMutableRawPointer.allocate(
            byteCount: Int(size),
            alignment: MemoryLayout<AudioBufferList>.alignment
        )
        defer { raw.deallocate() }
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, raw) == noErr else {
            return false
        }
        let bufList = raw.assumingMemoryBound(to: AudioBufferList.self)
        return bufList.pointee.mNumberBuffers > 0
    }

    private static func outputChannelCount(_ dev: AudioDeviceID) -> Int {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyStreamConfiguration,
            mScope: kAudioObjectPropertyScopeOutput,
            mElement: kAudioObjectPropertyElementMain
        )
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(dev, &addr, 0, nil, &size) == noErr, size > 0 else {
            return 0
        }
        let raw = UnsafeMutableRawPointer.allocate(
            byteCount: Int(size),
            alignment: MemoryLayout<AudioBufferList>.alignment
        )
        defer { raw.deallocate() }
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, raw) == noErr else {
            return 0
        }
        let audioBufferList = UnsafeMutableAudioBufferListPointer(raw.assumingMemoryBound(to: AudioBufferList.self))
        return audioBufferList.reduce(0) { $0 + Int($1.mNumberChannels) }
    }

    private static func deviceUID(_ dev: AudioDeviceID) -> String? {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyDeviceUID,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
        var uidRef: Unmanaged<CFString>?
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, &uidRef) == noErr,
              let retained = uidRef?.takeRetainedValue()
        else {
            return nil
        }
        return retained as String
    }

    private static func deviceTransportType(_ dev: AudioDeviceID) -> UInt32? {
        var addr = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyTransportType,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var size = UInt32(MemoryLayout<UInt32>.size)
        var transport: UInt32 = 0
        guard AudioObjectGetPropertyData(dev, &addr, 0, nil, &size, &transport) == noErr else {
            return nil
        }
        return transport
    }

    private static func candidateElements(for dev: AudioDeviceID, selector: AudioObjectPropertySelector) -> [UInt32] {
        if isPropertySettable(dev: dev, selector: selector, element: kAudioObjectPropertyElementMain) {
            return [kAudioObjectPropertyElementMain]
        }
        let chCount = max(2, min(8, outputChannelCount(dev)))
        var channels: [UInt32] = []
        for elem in UInt32(1)...UInt32(chCount) {
            if isPropertySettable(dev: dev, selector: selector, element: elem) {
                channels.append(elem)
            }
        }
        return channels
    }

    private static func isPropertySettable(
        dev: AudioDeviceID,
        selector: AudioObjectPropertySelector,
        element: UInt32
    ) -> Bool {
        var addr = AudioObjectPropertyAddress(
            mSelector: selector,
            mScope: kAudioObjectPropertyScopeOutput,
            mElement: element
        )
        guard AudioObjectHasProperty(dev, &addr) else {
            return false
        }
        var settable: DarwinBoolean = false
        guard AudioObjectIsPropertySettable(dev, &addr, &settable) == noErr else {
            return false
        }
        return settable.boolValue
    }

    private static func planMuteBackup(deviceID: AudioDeviceID, deviceUID: String) -> AudioMuteBackupEntry? {
        let muteElements = candidateElements(for: deviceID, selector: kAudioDevicePropertyMute)
        if !muteElements.isEmpty {
            var backups: [AudioMuteElementBackup] = []
            for elem in muteElements {
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyMute,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: elem
                )
                var mutedVal: UInt32 = 0
                var size = UInt32(MemoryLayout<UInt32>.size)
                guard AudioObjectGetPropertyData(deviceID, &addr, 0, nil, &size, &mutedVal) == noErr else {
                    continue
                }
                if mutedVal == 0 {
                    backups.append(AudioMuteElementBackup(element: elem, muteValue: 0, volumeValue: nil))
                }
            }
            guard !backups.isEmpty else {
                // Already muted by the local user; never disturb or auto-unmute on exit.
                return nil
            }
            return AudioMuteBackupEntry(
                deviceUID: deviceUID,
                deviceID: deviceID,
                kind: .mute,
                elements: backups
            )
        }

        let volumeElements = candidateElements(for: deviceID, selector: kAudioDevicePropertyVolumeScalar)
        if !volumeElements.isEmpty {
            var backups: [AudioMuteElementBackup] = []
            for elem in volumeElements {
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyVolumeScalar,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: elem
                )
                var vol: Float32 = 0
                var size = UInt32(MemoryLayout<Float32>.size)
                guard AudioObjectGetPropertyData(deviceID, &addr, 0, nil, &size, &vol) == noErr else {
                    continue
                }
                if vol > 0.001 {
                    backups.append(AudioMuteElementBackup(element: elem, muteValue: nil, volumeValue: Float(vol)))
                }
            }
            guard !backups.isEmpty else {
                return nil
            }
            return AudioMuteBackupEntry(
                deviceUID: deviceUID,
                deviceID: deviceID,
                kind: .volumeScalar,
                elements: backups
            )
        }

        return nil
    }

    private static func applyMuteEntry(_ entry: AudioMuteBackupEntry, deviceID: AudioDeviceID) -> Bool {
        var anyOK = false
        for el in entry.elements {
            switch entry.kind {
            case .mute:
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyMute,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: el.element
                )
                var muted: UInt32 = 1
                let err = AudioObjectSetPropertyData(
                    deviceID,
                    &addr,
                    0,
                    nil,
                    UInt32(MemoryLayout<UInt32>.size),
                    &muted
                )
                if err == noErr {
                    anyOK = true
                }
            case .volumeScalar:
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyVolumeScalar,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: el.element
                )
                var zero: Float32 = 0.0
                let err = AudioObjectSetPropertyData(
                    deviceID,
                    &addr,
                    0,
                    nil,
                    UInt32(MemoryLayout<Float32>.size),
                    &zero
                )
                if err == noErr {
                    anyOK = true
                }
            }
        }
        return anyOK
    }

    private static func restoreDeviceEntry(_ entry: AudioMuteBackupEntry, deviceID: AudioDeviceID) -> Bool {
        var anyOK = false
        for el in entry.elements {
            switch entry.kind {
            case .mute:
                guard let origMute = el.muteValue else { continue }
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyMute,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: el.element
                )
                guard isPropertySettable(dev: deviceID, selector: kAudioDevicePropertyMute, element: el.element) else {
                    continue
                }
                var val = origMute
                let err = AudioObjectSetPropertyData(
                    deviceID,
                    &addr,
                    0,
                    nil,
                    UInt32(MemoryLayout<UInt32>.size),
                    &val
                )
                if err == noErr {
                    anyOK = true
                }
            case .volumeScalar:
                guard let origVol = el.volumeValue else { continue }
                var addr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyVolumeScalar,
                    mScope: kAudioObjectPropertyScopeOutput,
                    mElement: el.element
                )
                guard isPropertySettable(dev: deviceID, selector: kAudioDevicePropertyVolumeScalar, element: el.element) else {
                    continue
                }
                var val = Float32(max(0.0, min(1.0, origVol)))
                let err = AudioObjectSetPropertyData(
                    deviceID,
                    &addr,
                    0,
                    nil,
                    UInt32(MemoryLayout<Float32>.size),
                    &val
                )
                if err == noErr {
                    anyOK = true
                }
            }
        }
        return anyOK
    }
}
