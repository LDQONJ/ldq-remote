import Foundation

public enum AnnexBConverter {
    private static let startCode = Data([0x00, 0x00, 0x00, 0x01])

    /// Converts VideoToolbox length-prefixed AVCC/HVCC NAL units into Annex-B start-code byte stream.
    /// On IDR keyframes, prepends parameter sets (SPS/PPS for H.264, VPS/SPS/PPS for HEVC) if not already present.
    public static func convertLengthPrefixedNALUs(
        _ lengthPrefixedData: Data,
        nalLengthFieldBytes: Int = 4,
        parameterSets: [Data],
        isIDR: Bool,
        isHEVC: Bool
    ) -> Data {
        guard nalLengthFieldBytes == 1 || nalLengthFieldBytes == 2 || nalLengthFieldBytes == 4 else {
            return Data()
        }

        var nalus: [Data] = []
        var offset = lengthPrefixedData.startIndex
        let end = lengthPrefixedData.endIndex

        while offset + nalLengthFieldBytes <= end {
            var naluLen = 0
            for i in 0..<nalLengthFieldBytes {
                naluLen = (naluLen << 8) | Int(lengthPrefixedData[offset + i])
            }
            offset += nalLengthFieldBytes
            if naluLen <= 0 || offset + naluLen > end {
                break
            }
            nalus.append(lengthPrefixedData[offset..<(offset + naluLen)])
            offset += naluLen
        }

        guard !nalus.isEmpty else {
            return Data()
        }

        var out = Data(capacity: lengthPrefixedData.count + parameterSets.count * 16 + nalus.count * 4)
        if isIDR && !parameterSets.isEmpty {
            let hasLeadingParamSet = containsLeadingParameterSet(nalus[0], isHEVC: isHEVC)
            if !hasLeadingParamSet {
                for ps in parameterSets where !ps.isEmpty {
                    out.append(startCode)
                    out.append(ps)
                }
            }
        }

        for nalu in nalus {
            out.append(startCode)
            out.append(nalu)
        }
        return out
    }

    private static func containsLeadingParameterSet(_ firstNALU: Data, isHEVC: Bool) -> Bool {
        guard let b0 = firstNALU.first else { return false }
        if isHEVC {
            let naluType = (b0 >> 1) & 0x3F
            return naluType == 32 || naluType == 33 || naluType == 34
        } else {
            let naluType = b0 & 0x1F
            return naluType == 7 || naluType == 8
        }
    }
}
