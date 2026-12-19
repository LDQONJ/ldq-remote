import AppKit
import CoreVideo
import Foundation
import LdqStreamerCore
import Metal
import MetalKit
import simd

private let metalNV12ShaderSource = """
#include <metal_stdlib>
using namespace metal;

struct VertexOut {
    float4 position [[position]];
    float2 texCoord;
};

struct DrawParams {
    float4 ndcRect;      // (left, bottom, right, top)
    float4 uvRect;       // (u0, v0, u1, v1)
    float  isFullRange;  // 1.0 = full range, 0.0 = video range
    float  isBT709;      // 1.0 = BT.709, 0.0 = BT.601
    float2 _pad;
};

vertex VertexOut nv12Vertex(uint vid [[vertex_id]], constant DrawParams& params [[buffer(0)]]) {
    float2 corners[4] = {
        float2(params.ndcRect.x, params.ndcRect.w), // top-left
        float2(params.ndcRect.x, params.ndcRect.y), // bottom-left
        float2(params.ndcRect.z, params.ndcRect.w), // top-right
        float2(params.ndcRect.z, params.ndcRect.y)  // bottom-right
    };
    float2 uvs[4] = {
        float2(params.uvRect.x, params.uvRect.y),
        float2(params.uvRect.x, params.uvRect.w),
        float2(params.uvRect.z, params.uvRect.y),
        float2(params.uvRect.z, params.uvRect.w)
    };
    VertexOut out;
    out.position = float4(corners[vid], 0.0, 1.0);
    out.texCoord = uvs[vid];
    return out;
}

fragment float4 nv12Fragment(
    VertexOut in [[stage_in]],
    texture2d<float> yTex [[texture(0)]],
    texture2d<float> uvTex [[texture(1)]],
    constant DrawParams& params [[buffer(0)]]
) {
    constexpr sampler s(mag_filter::linear, min_filter::linear, address::clamp_to_edge);
    float yRaw = yTex.sample(s, in.texCoord).r;
    float2 uvRaw = uvTex.sample(s, in.texCoord).rg;

    float y = params.isFullRange > 0.5 ? yRaw : ((yRaw - 16.0 / 255.0) * (255.0 / 219.0));
    float cb = params.isFullRange > 0.5 ? (uvRaw.x - 0.5) : ((uvRaw.x - 128.0 / 255.0) * (255.0 / 224.0));
    float cr = params.isFullRange > 0.5 ? (uvRaw.y - 0.5) : ((uvRaw.y - 128.0 / 255.0) * (255.0 / 224.0));

    float3 rgb;
    if (params.isBT709 > 0.5) {
        rgb.r = y + 1.5748 * cr;
        rgb.g = y - 0.187324 * cb - 0.468124 * cr;
        rgb.b = y + 1.8556 * cb;
    } else {
        rgb.r = y + 1.402 * cr;
        rgb.g = y - 0.344136 * cb - 0.714136 * cr;
        rgb.b = y + 1.772 * cb;
    }
    return float4(saturate(rgb), 1.0);
}
"""

private struct DrawParamsUniform {
    var ndcRect: SIMD4<Float>
    var uvRect: SIMD4<Float>
    var isFullRange: Float
    var isBT709: Float
    var pad: SIMD2<Float> = .zero
}

/// Zero-copy Metal NV12 renderer backed by `CVMetalTextureCache`.
final class MetalVideoRenderer: NSObject, MTKViewDelegate {
    private let mtkView: MTKView
    private let commandQueue: MTLCommandQueue?
    private let pipelineState: MTLRenderPipelineState?
    private var textureCache: CVMetalTextureCache?

    private let frameLock = NSLock()
    private var pendingPixelBuffer: CVPixelBuffer?
    private var currentPixelBuffer: CVPixelBuffer?
    private var streamWidth: Int = 1920
    private var streamHeight: Int = 1080
    private var bottomReservePoints: Double = 0.0
    private var renderScheduled: Bool = false

    init?(mtkView: MTKView) {
        self.mtkView = mtkView
        guard let device = mtkView.device ?? MTLCreateSystemDefaultDevice() else {
            return nil
        }
        mtkView.device = device
        mtkView.colorPixelFormat = .bgra8Unorm
        mtkView.clearColor = MTLClearColor(red: 0, green: 0, blue: 0, alpha: 1)
        mtkView.framebufferOnly = true
        mtkView.isPaused = true
        mtkView.enableSetNeedsDisplay = false

        self.commandQueue = device.makeCommandQueue()

        var cache: CVMetalTextureCache?
        CVMetalTextureCacheCreate(kCFAllocatorDefault, nil, device, nil, &cache)
        self.textureCache = cache

        if let lib = try? device.makeLibrary(source: metalNV12ShaderSource, options: nil),
           let vfn = lib.makeFunction(name: "nv12Vertex"),
           let ffn = lib.makeFunction(name: "nv12Fragment") {
            let desc = MTLRenderPipelineDescriptor()
            desc.vertexFunction = vfn
            desc.fragmentFunction = ffn
            desc.colorAttachments[0].pixelFormat = mtkView.colorPixelFormat
            self.pipelineState = try? device.makeRenderPipelineState(descriptor: desc)
        } else {
            self.pipelineState = nil
        }

        super.init()
        mtkView.delegate = self
    }

    func updateStreamSize(width: Int, height: Int) {
        frameLock.lock()
        streamWidth = max(1, width)
        streamHeight = max(1, height)
        frameLock.unlock()
        requestRenderOnMain()
    }

    func updateBottomReservePoints(_ points: Double) {
        let clamped = max(0.0, points)
        frameLock.lock()
        let changed = abs(bottomReservePoints - clamped) > 0.01
        bottomReservePoints = clamped
        frameLock.unlock()
        if changed {
            requestRenderOnMain()
        }
    }

    func snapshotCurrentPixelBuffer() -> CVPixelBuffer? {
        frameLock.lock()
        defer { frameLock.unlock() }
        return pendingPixelBuffer ?? currentPixelBuffer
    }

    func present(pixelBuffer: CVPixelBuffer) {
        frameLock.lock()
        pendingPixelBuffer = pixelBuffer
        let w = CVPixelBufferGetWidth(pixelBuffer)
        let h = CVPixelBufferGetHeight(pixelBuffer)
        let clean = Self.resolvedCleanRect(for: pixelBuffer, planeW: w, planeH: h)
        if clean.width > 0 && clean.height > 0 {
            streamWidth = clean.width
            streamHeight = clean.height
        }
        let needDispatch = !renderScheduled
        renderScheduled = true
        frameLock.unlock()

        if needDispatch {
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.frameLock.lock()
                self.renderScheduled = false
                if let next = self.pendingPixelBuffer {
                    self.currentPixelBuffer = next
                    self.pendingPixelBuffer = nil
                }
                self.frameLock.unlock()
                self.mtkView.draw()
            }
        }
    }

    func clearFrame() {
        frameLock.lock()
        pendingPixelBuffer = nil
        currentPixelBuffer = nil
        frameLock.unlock()
        requestRenderOnMain()
    }

    private func requestRenderOnMain() {
        DispatchQueue.main.async { [weak self] in
            self?.mtkView.draw()
        }
    }

    // MARK: - MTKViewDelegate

    func mtkView(_ view: MTKView, drawableSizeWillChange size: CGSize) {
        _ = size
        view.draw()
    }

    func draw(in view: MTKView) {
        frameLock.lock()
        if let next = pendingPixelBuffer {
            currentPixelBuffer = next
            pendingPixelBuffer = nil
        }
        let pb = currentPixelBuffer
        let sw = streamWidth
        let sh = streamHeight
        frameLock.unlock()

        guard let rpd = view.currentRenderPassDescriptor,
              let drawable = view.currentDrawable,
              let commandBuffer = commandQueue?.makeCommandBuffer(),
              let encoder = commandBuffer.makeRenderCommandEncoder(descriptor: rpd)
        else {
            return
        }

        let syncPresent = (view.window?.inLiveResize == true)
        if let metalLayer = view.layer as? CAMetalLayer {
            metalLayer.presentsWithTransaction = syncPresent
        }

        defer {
            encoder.endEncoding()
            if syncPresent {
                commandBuffer.commit()
                commandBuffer.waitUntilScheduled()
                drawable.present()
            } else {
                commandBuffer.present(drawable)
                commandBuffer.commit()
            }
        }

        guard let pb,
              let pipelineState,
              let textureCache
        else {
            return
        }

        let planeCount = CVPixelBufferGetPlaneCount(pb)
        guard planeCount >= 2 else { return }

        let yW = CVPixelBufferGetWidthOfPlane(pb, 0)
        let yH = CVPixelBufferGetHeightOfPlane(pb, 0)
        let uvW = CVPixelBufferGetWidthOfPlane(pb, 1)
        let uvH = CVPixelBufferGetHeightOfPlane(pb, 1)

        var yTexRef: CVMetalTexture?
        var uvTexRef: CVMetalTexture?
        let stY = CVMetalTextureCacheCreateTextureFromImage(
            kCFAllocatorDefault,
            textureCache,
            pb,
            nil,
            .r8Unorm,
            yW,
            yH,
            0,
            &yTexRef
        )
        let stUV = CVMetalTextureCacheCreateTextureFromImage(
            kCFAllocatorDefault,
            textureCache,
            pb,
            nil,
            .rg8Unorm,
            uvW,
            uvH,
            1,
            &uvTexRef
        )
        guard stY == kCVReturnSuccess,
              stUV == kCVReturnSuccess,
              let yTexRef,
              let uvTexRef,
              let yTex = CVMetalTextureGetTexture(yTexRef),
              let uvTex = CVMetalTextureGetTexture(uvTexRef)
        else {
            return
        }

        let clean = Self.resolvedCleanRect(for: pb, planeW: yW, planeH: yH)
        let effectiveW = clean.width > 0 ? clean.width : sw
        let effectiveH = clean.height > 0 ? clean.height : sh

        let viewW = max(1.0, Double(view.drawableSize.width))
        let viewH = max(1.0, Double(view.drawableSize.height))
        frameLock.lock()
        let reservePt = bottomReservePoints
        frameLock.unlock()
        let scaleY = view.bounds.height > 1.0
            ? Double(view.drawableSize.height) / Double(view.bounds.height)
            : Double(view.window?.backingScaleFactor ?? 1.0)
        let reservePx = max(0.0, reservePt * scaleY)
        let availH = max(1.0, viewH - (viewH > reservePx + 1.0 ? reservePx : 0.0))
        let fit = computeAspectFitRect(
            containerWidth: viewW,
            containerHeight: availH,
            streamWidth: effectiveW,
            streamHeight: effectiveH
        )

        let leftNDC = Float((fit.x / viewW) * 2.0 - 1.0)
        let rightNDC = Float(((fit.x + fit.width) / viewW) * 2.0 - 1.0)
        // fit.y is top-down in container coordinates; Metal NDC y goes -1 (bottom) to +1 (top).
        let topNDC = Float(1.0 - (fit.y / viewH) * 2.0)
        let bottomNDC = Float(1.0 - ((fit.y + fit.height) / viewH) * 2.0)

        let pixFmt = CVPixelBufferGetPixelFormatType(pb)
        let isFull = (pixFmt == kCVPixelFormatType_420YpCbCr8BiPlanarFullRange) ? Float(1.0) : Float(0.0)
        var isBT709: Float = 1.0
        if let matrixRef = CVBufferCopyAttachment(pb, kCVImageBufferYCbCrMatrixKey, nil) {
            let matrixStr = matrixRef as? String ?? ""
            if matrixStr == (kCVImageBufferYCbCrMatrix_ITU_R_601_4 as String) {
                isBT709 = 0.0
            }
        }

        var params = DrawParamsUniform(
            ndcRect: SIMD4<Float>(leftNDC, bottomNDC, rightNDC, topNDC),
            uvRect: clean.uvRect,
            isFullRange: isFull,
            isBT709: isBT709
        )

        encoder.setRenderPipelineState(pipelineState)
        encoder.setVertexBytes(&params, length: MemoryLayout<DrawParamsUniform>.stride, index: 0)
        encoder.setFragmentBytes(&params, length: MemoryLayout<DrawParamsUniform>.stride, index: 0)
        encoder.setFragmentTexture(yTex, index: 0)
        encoder.setFragmentTexture(uvTex, index: 1)
        encoder.drawPrimitives(type: .triangleStrip, vertexStart: 0, vertexCount: 4)
    }

    private static func resolvedCleanRect(
        for pb: CVPixelBuffer,
        planeW: Int,
        planeH: Int
    ) -> (width: Int, height: Int, uvRect: SIMD4<Float>) {
        guard planeW > 0, planeH > 0 else {
            return (0, 0, SIMD4<Float>(0, 0, 1, 1))
        }
        let clean = CVImageBufferGetCleanRect(pb)
        guard !clean.isNull, !clean.isInfinite else {
            return (planeW, planeH, SIMD4<Float>(0, 0, 1, 1))
        }
        let fw = Double(planeW)
        let fh = Double(planeH)
        let minX = min(max(0.0, Double(clean.origin.x)), fw)
        let minY = min(max(0.0, Double(clean.origin.y)), fh)
        let maxX = min(max(minX, Double(clean.origin.x + clean.size.width)), fw)
        let maxY = min(max(minY, Double(clean.origin.y + clean.size.height)), fh)
        let cw = maxX - minX
        let ch = maxY - minY
        guard cw >= 1.0, ch >= 1.0 else {
            return (planeW, planeH, SIMD4<Float>(0, 0, 1, 1))
        }
        return (
            width: Int(cw.rounded()),
            height: Int(ch.rounded()),
            uvRect: SIMD4<Float>(
                Float(minX / fw),
                Float(minY / fh),
                Float(maxX / fw),
                Float(maxY / fh)
            )
        )
    }
}
