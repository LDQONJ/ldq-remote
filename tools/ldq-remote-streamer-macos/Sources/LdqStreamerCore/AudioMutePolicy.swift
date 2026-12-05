import Foundation

public struct AudioMuteElementBackup: Codable, Equatable, Sendable {
    public let element: UInt32
    public let muteValue: UInt32?
    public let volumeValue: Float?

    public init(element: UInt32, muteValue: UInt32? = nil, volumeValue: Float? = nil) {
        self.element = element
        self.muteValue = muteValue
        self.volumeValue = volumeValue
    }
}

public struct AudioMuteBackupEntry: Codable, Equatable, Sendable {
    public enum ControlKind: String, Codable, Sendable {
        case mute
        case volumeScalar
    }

    public let deviceUID: String
    public let deviceID: UInt32
    public let kind: ControlKind
    public let elements: [AudioMuteElementBackup]

    public init(
        deviceUID: String,
        deviceID: UInt32,
        kind: ControlKind,
        elements: [AudioMuteElementBackup]
    ) {
        self.deviceUID = deviceUID
        self.deviceID = deviceID
        self.kind = kind
        self.elements = elements
    }
}

public struct AudioMuteBackupRecord: Codable, Equatable, Sendable {
    public static let currentVersion = 1

    public let version: Int
    public let pid: Int32
    public let createdUnixMs: Int64
    public let entries: [AudioMuteBackupEntry]

    public init(
        version: Int = AudioMuteBackupRecord.currentVersion,
        pid: Int32,
        createdUnixMs: Int64,
        entries: [AudioMuteBackupEntry]
    ) {
        self.version = version
        self.pid = pid
        self.createdUnixMs = createdUnixMs
        self.entries = entries
    }

    public func encodePrettyJSON() throws -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        return try encoder.encode(self)
    }

    public static func decodeJSON(_ data: Data) throws -> AudioMuteBackupRecord {
        let decoder = JSONDecoder()
        return try decoder.decode(AudioMuteBackupRecord.self, from: data)
    }
}

public enum AudioMutePolicy {
    // 'virt' ('t','r','i','v' big-endian FourCC: kAudioDeviceTransportTypeVirtual)
    public static let virtualTransportType: UInt32 = 0x76697274

    public static func shouldManageDevice(
        hasOutputStreams: Bool,
        transportType: UInt32
    ) -> Bool {
        guard hasOutputStreams else {
            return false
        }
        return transportType != virtualTransportType
    }

    /// Merges newly muted endpoint backups into an existing backup list while preserving the original
    /// pre-session entry if the same device UID/ID was already backed up.
    public static func mergeBackupEntries(
        existing: [AudioMuteBackupEntry],
        adding candidate: AudioMuteBackupEntry
    ) -> [AudioMuteBackupEntry] {
        let alreadyPresent = existing.contains { entry in
            if !entry.deviceUID.isEmpty && !candidate.deviceUID.isEmpty {
                return entry.deviceUID == candidate.deviceUID
            }
            return entry.deviceID != 0 && entry.deviceID == candidate.deviceID
        }
        if alreadyPresent {
            return existing
        }
        return existing + [candidate]
    }
}
