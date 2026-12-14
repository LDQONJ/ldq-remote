import Foundation

public struct DisplayOriginSnapshot: Codable, Equatable, Sendable {
    public let displayID: UInt32
    public let vendorNumber: UInt32
    public let modelNumber: UInt32
    public let serialNumber: UInt32
    public let isBuiltin: Bool
    public let x: Int32
    public let y: Int32
    public let isMain: Bool

    public init(
        displayID: UInt32,
        vendorNumber: UInt32,
        modelNumber: UInt32,
        serialNumber: UInt32,
        isBuiltin: Bool,
        x: Int32,
        y: Int32,
        isMain: Bool
    ) {
        self.displayID = displayID
        self.vendorNumber = vendorNumber
        self.modelNumber = modelNumber
        self.serialNumber = serialNumber
        self.isBuiltin = isBuiltin
        self.x = x
        self.y = y
        self.isMain = isMain
    }
}

public struct PhysicalDisplayModeBackup: Codable, Equatable, Sendable {
    public let displayID: UInt32
    public let vendorNumber: UInt32
    public let modelNumber: UInt32
    public let serialNumber: UInt32
    public let isBuiltin: Bool
    public let logicalWidth: Int
    public let logicalHeight: Int
    public let pixelWidth: Int
    public let pixelHeight: Int
    public let refreshRate: Double

    public init(
        displayID: UInt32,
        vendorNumber: UInt32,
        modelNumber: UInt32,
        serialNumber: UInt32,
        isBuiltin: Bool,
        logicalWidth: Int,
        logicalHeight: Int,
        pixelWidth: Int,
        pixelHeight: Int,
        refreshRate: Double
    ) {
        self.displayID = displayID
        self.vendorNumber = vendorNumber
        self.modelNumber = modelNumber
        self.serialNumber = serialNumber
        self.isBuiltin = isBuiltin
        self.logicalWidth = logicalWidth
        self.logicalHeight = logicalHeight
        self.pixelWidth = pixelWidth
        self.pixelHeight = pixelHeight
        self.refreshRate = refreshRate
    }
}

public struct DisplayTopologyBackupRecord: Codable, Equatable, Sendable {
    public static let currentVersion = 1

    public let version: Int
    public let pid: Int32
    public let createdUnixMs: Int64
    public let entries: [DisplayOriginSnapshot]
    public let physicalModeBackups: [PhysicalDisplayModeBackup]?

    public init(
        version: Int = DisplayTopologyBackupRecord.currentVersion,
        pid: Int32,
        createdUnixMs: Int64,
        entries: [DisplayOriginSnapshot],
        physicalModeBackups: [PhysicalDisplayModeBackup]? = nil
    ) {
        self.version = version
        self.pid = pid
        self.createdUnixMs = createdUnixMs
        self.entries = entries
        self.physicalModeBackups = physicalModeBackups
    }

    public func encodePrettyJSON() throws -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        return try encoder.encode(self)
    }

    public static func decodeJSON(_ data: Data) throws -> DisplayTopologyBackupRecord {
        let decoder = JSONDecoder()
        return try decoder.decode(DisplayTopologyBackupRecord.self, from: data)
    }
}

public struct LivePhysicalDisplayInfo: Equatable, Sendable {
    public let displayID: UInt32
    public let vendorNumber: UInt32
    public let modelNumber: UInt32
    public let serialNumber: UInt32
    public let isBuiltin: Bool

    public init(
        displayID: UInt32,
        vendorNumber: UInt32,
        modelNumber: UInt32,
        serialNumber: UInt32,
        isBuiltin: Bool
    ) {
        self.displayID = displayID
        self.vendorNumber = vendorNumber
        self.modelNumber = modelNumber
        self.serialNumber = serialNumber
        self.isBuiltin = isBuiltin
    }
}

public struct DisplayTopologyTarget: Equatable, Sendable {
    public let displayID: UInt32
    public let x: Int32
    public let y: Int32
    public let isMain: Bool

    public init(displayID: UInt32, x: Int32, y: Int32, isMain: Bool) {
        self.displayID = displayID
        self.x = x
        self.y = y
        self.isMain = isMain
    }
}

public enum DisplayTopologyPolicy {
    public static let virtualVendorID: UInt32 = 0x4C44

    /// Matches saved physical display snapshots onto currently connected live physical displays
    /// and ensures a valid primary display sits at origin (0, 0).
    public static func matchRestoreTargets(
        saved: [DisplayOriginSnapshot],
        live: [LivePhysicalDisplayInfo]
    ) -> [DisplayTopologyTarget] {
        guard !saved.isEmpty, !live.isEmpty else {
            return []
        }

        var usedLiveIDs = Set<UInt32>()
        var unmatchedSavedIndices: [Int] = []
        var matched: [(liveID: UInt32, snap: DisplayOriginSnapshot)] = []

        func hasHardwareSignature(_ snap: DisplayOriginSnapshot) -> Bool {
            snap.vendorNumber != 0 || snap.modelNumber != 0 || snap.serialNumber != 0
        }

        func hardwareMatches(_ snap: DisplayOriginSnapshot, _ cand: LivePhysicalDisplayInfo) -> Bool {
            snap.vendorNumber == cand.vendorNumber
                && snap.modelNumber == cand.modelNumber
                && snap.serialNumber == cand.serialNumber
                && snap.isBuiltin == cand.isBuiltin
        }

        for (idx, snap) in saved.enumerated() {
            guard hasHardwareSignature(snap) else {
                unmatchedSavedIndices.append(idx)
                continue
            }
            if let exact = live.first(where: { cand in
                cand.displayID != 0 && !usedLiveIDs.contains(cand.displayID)
                    && cand.displayID == snap.displayID
                    && hardwareMatches(snap, cand)
            }) {
                usedLiveIDs.insert(exact.displayID)
                matched.append((exact.displayID, snap))
            } else if let hwMatch = live.first(where: { cand in
                cand.displayID != 0 && !usedLiveIDs.contains(cand.displayID)
                    && hardwareMatches(snap, cand)
            }) {
                usedLiveIDs.insert(hwMatch.displayID)
                matched.append((hwMatch.displayID, snap))
            } else {
                unmatchedSavedIndices.append(idx)
            }
        }

        for idx in unmatchedSavedIndices {
            let snap = saved[idx]
            if snap.displayID != 0,
               let idMatch = live.first(where: { cand in
                   cand.displayID == snap.displayID && !usedLiveIDs.contains(cand.displayID)
               })
            {
                usedLiveIDs.insert(idMatch.displayID)
                matched.append((idMatch.displayID, snap))
            }
        }

        guard !matched.isEmpty else {
            return []
        }

        let hasOriginZero = matched.contains { $0.snap.x == 0 && $0.snap.y == 0 }
        let anchorIndex: Int
        if let zeroIdx = matched.firstIndex(where: { $0.snap.x == 0 && $0.snap.y == 0 }) {
            anchorIndex = zeroIdx
        } else if let mainIdx = matched.firstIndex(where: { $0.snap.isMain }) {
            anchorIndex = mainIdx
        } else {
            anchorIndex = 0
        }

        let shiftX: Int32 = hasOriginZero ? 0 : matched[anchorIndex].snap.x
        let shiftY: Int32 = hasOriginZero ? 0 : matched[anchorIndex].snap.y

        var ordered: [DisplayTopologyTarget] = []
        ordered.reserveCapacity(matched.count)

        let anchorItem = matched[anchorIndex]
        ordered.append(DisplayTopologyTarget(
            displayID: anchorItem.liveID,
            x: anchorItem.snap.x &- shiftX,
            y: anchorItem.snap.y &- shiftY,
            isMain: true
        ))

        for (idx, item) in matched.enumerated() where idx != anchorIndex {
            let nx = item.snap.x &- shiftX
            let ny = item.snap.y &- shiftY
            ordered.append(DisplayTopologyTarget(
                displayID: item.liveID,
                x: nx,
                y: ny,
                isMain: nx == 0 && ny == 0
            ))
        }
        return ordered
    }
}
