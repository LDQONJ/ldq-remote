package com.ldq.rdp

import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.host.AndroidHostImeService
import com.ldq.rdp.host.AndroidHostMode
import com.ldq.rdp.host.AndroidHostQrGenerator
import com.ldq.rdp.host.AndroidHostStreamerServer
import com.ldq.rdp.host.HostDelayScheduler
import com.ldq.rdp.host.HostEditorAction
import com.ldq.rdp.host.HostEditorKey
import com.ldq.rdp.host.HostEncoderQpBounds
import com.ldq.rdp.host.HostInputActions
import com.ldq.rdp.host.HostInputTranslator
import com.ldq.rdp.host.VideoBitstreamPacker
import com.ldq.rdp.input.ContinuedTouchStrokeSpec
import com.ldq.rdp.input.WindowFocusEvaluator
import com.ldq.rdp.host.computeEffectiveEncoderBitrateBps
import com.ldq.rdp.host.computeFpsCompensatedBitrateBps
import com.ldq.rdp.host.computeHostEncoderQpBounds
import com.ldq.rdp.host.computeHostInitialBitrateBps
import com.ldq.rdp.host.computeHostStreamDimensions
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.nio.ByteBuffer
import java.nio.ByteOrder
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private class FakeHostInputActions(
  var controlReady: Boolean = true,
) : HostInputActions {
  data class RecordedDragSegment(
    val from: Pair<Float, Float>,
    val to: Pair<Float, Float>,
    val durationMs: Long,
    val willContinue: Boolean,
  )

  data class RecordedTouchStep(
    val specs: List<ContinuedTouchStrokeSpec>,
    val durationMs: Long,
  )

  val pointerMoves = mutableListOf<Pair<Float, Float>>()
  val guideRipples = mutableListOf<Triple<Pair<Float, Float>, String?, Boolean>>()
  val taps = mutableListOf<Triple<Float, Float, Long>>()
  val strokes = mutableListOf<Pair<List<Pair<Float, Float>>, Long>>()
  val multiTouches = mutableListOf<List<Pair<List<Pair<Float, Float>>, Long>>>()
  val touchSteps = mutableListOf<RecordedTouchStep>()
  val navActions = mutableListOf<Int>()
  val injectedTexts = mutableListOf<String>()
  var backspaceCount = 0
  var imeEnterCount = 0
  var imePickerCalls = 0
  val editorKeys = mutableListOf<Pair<HostEditorKey, Boolean>>()
  val editorActions = mutableListOf<HostEditorAction>()
  val continuedSegments = mutableListOf<RecordedDragSegment>()
  var dragHandleToken = "handle-1"
  var screenInteractive: Boolean = true
  var wakeOnCall: Boolean = true
  var wakeCalls: Int = 0
  private var nextCallback: ((Boolean, Any) -> Unit)? = null
  private var nextTouchCallback: ((Boolean, Map<Int, Any>) -> Unit)? = null
  private var touchTokenCounter = 0

  override fun isControlInjectionReady(): Boolean = controlReady

  override fun isScreenInteractive(): Boolean = screenInteractive

  override fun wakeScreen(): Boolean {
    wakeCalls++
    if (wakeOnCall) {
      screenInteractive = true
    }
    return true
  }

  override fun showGuidePointer(x: Float, y: Float) {
    pointerMoves.add(x to y)
  }

  override fun showGuideRipple(x: Float, y: Float, label: String?, secondary: Boolean) {
    guideRipples.add(Triple(x to y, label, secondary))
  }

  override fun performTap(x: Float, y: Float, durationMs: Long): Boolean {
    taps.add(Triple(x, y, durationMs))
    return true
  }

  override fun performStroke(points: List<Pair<Float, Float>>, durationMs: Long): Boolean {
    strokes.add(points to durationMs)
    return true
  }

  override fun performMultiTouch(strokes: List<Pair<List<Pair<Float, Float>>, Long>>): Boolean {
    multiTouches.add(strokes)
    return true
  }

  override fun performNavAction(action: Int): Boolean {
    navActions.add(action)
    return true
  }

  override fun openInputMethodPicker(): Boolean {
    imePickerCalls++
    return true
  }

  override fun injectText(text: String): Boolean {
    injectedTexts.add(text)
    return true
  }

  override fun performBackspace(): Boolean {
    backspaceCount++
    return true
  }

  override fun performImeEnter(): Boolean {
    imeEnterCount++
    return true
  }

  override fun performEditorKey(key: HostEditorKey, shifted: Boolean): Boolean {
    editorKeys.add(key to shifted)
    return true
  }

  override fun performEditorContextAction(action: HostEditorAction): Boolean {
    editorActions.add(action)
    return true
  }

  override fun startContinuedDrag(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean {
    continuedSegments.add(RecordedDragSegment(fromX to fromY, toX to toY, durationMs, true))
    nextCallback = onDone
    return true
  }

  override fun continueDrag(
    prevHandle: Any,
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    willContinue: Boolean,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean {
    continuedSegments.add(RecordedDragSegment(fromX to fromY, toX to toY, durationMs, willContinue))
    nextCallback = if (willContinue) onDone else null
    return true
  }

  fun completeLastDragStep() {
    val cb = nextCallback ?: return
    nextCallback = null
    cb(true, dragHandleToken)
  }

  override fun dispatchContinuedTouchStep(
    strokes: List<ContinuedTouchStrokeSpec>,
    durationMs: Long,
    onDone: (completed: Boolean, handles: Map<Int, Any>) -> Unit,
  ): Boolean {
    touchSteps.add(RecordedTouchStep(strokes, durationMs))
    nextTouchCallback = onDone
    return true
  }

  fun completeLastTouchStep(completed: Boolean = true) {
    val step = touchSteps.lastOrNull()
    val cb = nextTouchCallback ?: return
    nextTouchCallback = null
    val handles = if (completed && step != null) {
      touchTokenCounter++
      step.specs
        .filter { it.willContinue }
        .associate { spec -> spec.pointerId to "touch-h-$touchTokenCounter-${spec.pointerId}" }
    } else {
      emptyMap()
    }
    cb(completed, handles)
  }
}

private class FakeDelayScheduler(
  private val nowProvider: () -> Long,
) : HostDelayScheduler {
  private data class ScheduledTask(
    val triggerAtMs: Long,
    val task: Runnable,
    var cancelled: Boolean = false,
  )

  private val tasks = mutableListOf<ScheduledTask>()

  override fun schedule(delayMs: Long, task: Runnable): () -> Unit {
    val entry = ScheduledTask(nowProvider() + delayMs, task)
    tasks.add(entry)
    return { entry.cancelled = true }
  }

  fun runDueTasks() {
    val now = nowProvider()
    val due = tasks.filter { !it.cancelled && it.triggerAtMs <= now }
    due.forEach {
      it.cancelled = true
      it.task.run()
    }
    tasks.removeAll { it.cancelled }
  }
}

class AndroidHostEngineTest {
  @Test
  fun videoBitstreamPackerPrependsCsdAndDropsPreIdrFramesWithContiguousSeq() {
    val packer = VideoBitstreamPacker(isHevc = true)
    val csd = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x42, 0x01)
    val pBefore = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x02, 0x11)
    val idr1 = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x26, 0x22)
    val pAfter = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x02, 0x33)
    val idr2WithCsd = csd + byteArrayOf(0x26, 0x44)

    assertNull(packer.processOutputBuffer(csd, isCodecConfig = true, isKeyFrame = false, ptsUs = 0L))
    assertNull(packer.processOutputBuffer(pBefore, isCodecConfig = false, isKeyFrame = false, ptsUs = 100L))

    val f1 = packer.processOutputBuffer(idr1, isCodecConfig = false, isKeyFrame = true, ptsUs = 200L)
    assertNotNull(f1)
    assertTrue(f1!!.isIdr)
    assertTrue(f1.isHevc)
    assertEquals(1L, f1.seq)
    assertArrayEquals(csd + idr1, f1.bitstream)

    val f2 = packer.processOutputBuffer(pAfter, isCodecConfig = false, isKeyFrame = false, ptsUs = 300L)
    assertNotNull(f2)
    assertFalse(f2!!.isIdr)
    assertEquals(2L, f2.seq)
    assertArrayEquals(pAfter, f2.bitstream)

    val f3 = packer.processOutputBuffer(idr2WithCsd, isCodecConfig = false, isKeyFrame = true, ptsUs = 400L)
    assertNotNull(f3)
    assertEquals(3L, f3!!.seq)
    // Already starts with cached CSD so must not duplicate CSD prefix.
    assertArrayEquals(idr2WithCsd, f3.bitstream)
  }

  @Test
  fun computeHostStreamDimensionsPreservesPortraitAspectAndAlignment() {
    val (pw, ph) = computeHostStreamDimensions(
      displayWidth = 1080,
      displayHeight = 2400,
      maxLongEdge = 1920,
      clientRequestedWidth = 1920,
      clientRequestedHeight = 1080,
    )
    assertTrue("expected portrait output (${pw}x${ph})", ph > pw)
    assertEquals(1920, ph)
    assertEquals(0, pw % 16)
    assertEquals(0, ph % 16)
    assertEquals(864, pw)

    val (lw, lh) = computeHostStreamDimensions(
      displayWidth = 2400,
      displayHeight = 1080,
      maxLongEdge = 1600,
    )
    assertTrue("expected landscape output (${lw}x${lh})", lw > lh)
    assertEquals(1600, lw)
    assertEquals(720, lh)
  }

  @Test
  fun hostInputTranslatorAutoDegradesWhenAccessibilityUnavailable() {
    val actions = FakeHostInputActions(controlReady = false)
    val translator = HostInputTranslator(actions)
    translator.updateGeometry(streamW = 1080, streamH = 2400, dispW = 1080, dispH = 2400)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    assertEquals(AndroidHostMode.VIEW_AND_GUIDE, translator.effectiveMode())

    translator.handleMouseMove(movePayload(300, 500))
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 300, y = 500))
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 300, y = 500))
    translator.handleSpecialAction(byteArrayOf(DirectStreamProtocol.SPECIAL_ANDROID_BACK.toByte()))

    assertTrue(actions.taps.isEmpty())
    assertTrue(actions.navActions.isEmpty())
    assertEquals(1, actions.pointerMoves.size)
    assertEquals(2, actions.guideRipples.size)
    assertEquals("点这里", actions.guideRipples[0].second)
    assertEquals("建议：返回上一页", actions.guideRipples[1].second)
  }

  @Test
  fun hostInputTranslatorContinuousDragMaintainsExactSegmentStartPoints() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // Left down -> drag > 14px -> start segment moves directly -> segment completes -> move more -> release -> segment completes.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 100, y = 200))
    fakeTime += 25L
    translator.handleMouseMove(movePayload(160, 260))
    assertEquals(1, actions.continuedSegments.size)
    assertEquals(100f to 200f, actions.continuedSegments[0].from)
    assertEquals(160f to 260f, actions.continuedSegments[0].to)
    assertEquals(16L, actions.continuedSegments[0].durationMs)
    assertTrue(actions.continuedSegments[0].willContinue)

    // Drag moves while initial stroke is in flight.
    fakeTime += 25L
    translator.handleMouseMove(movePayload(240, 340))
    actions.completeLastDragStep()
    assertEquals(2, actions.continuedSegments.size)
    // Continue segment must begin from exact previous dispatched endpoint (160,260) -> (240,340).
    assertEquals(160f to 260f, actions.continuedSegments[1].from)
    assertEquals(240f to 340f, actions.continuedSegments[1].to)
    assertTrue(actions.continuedSegments[1].willContinue)

    // Release while second segment is in flight -> defer release until completion.
    fakeTime += 25L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 300, y = 400))
    actions.completeLastDragStep()
    assertEquals(3, actions.continuedSegments.size)
    // Final release segment starts cleanly from previous segment endpoint (240,340) -> (300,400) with willContinue=false.
    assertEquals(240f to 340f, actions.continuedSegments[2].from)
    assertEquals(300f to 400f, actions.continuedSegments[2].to)
    assertFalse(actions.continuedSegments[2].willContinue)
  }

  @Test
  fun hostInputTranslatorIdleHoldSkipsNoOpAndResumesOnNextMove() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 500, y = 500))
    fakeTime += 16L
    translator.handleMouseMove(movePayload(400, 500))
    assertEquals(1, actions.continuedSegments.size)

    // Completing the segment when pointer hasn't moved must NOT enqueue an idle no-op segment.
    fakeTime += 16L
    actions.completeLastDragStep()
    assertEquals(1, actions.continuedSegments.size)

    // The next move resumes immediately using the held stroke handle.
    fakeTime += 20L
    translator.handleMouseMove(movePayload(300, 500))
    assertEquals(2, actions.continuedSegments.size)
    assertEquals(400f to 500f, actions.continuedSegments[1].from)
    assertEquals(300f to 500f, actions.continuedSegments[1].to)
    assertTrue(actions.continuedSegments[1].willContinue)

    // Pause > 60ms before release ends cleanly without synthetic fling velocity.
    fakeTime += 20L
    actions.completeLastDragStep()
    fakeTime += 70L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 300, y = 500))
    assertEquals(3, actions.continuedSegments.size)
    assertEquals(300f to 500f, actions.continuedSegments[2].from)
    assertEquals(300f to 500f, actions.continuedSegments[2].to)
    assertEquals(10L, actions.continuedSegments[2].durationMs)
    assertFalse(actions.continuedSegments[2].willContinue)
  }

  @Test
  fun hostInputTranslatorFastFlickPreservesReleaseVelocity() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // Part 1: Fast leftward flick released right at the last moved coordinate preserves trailing velocity.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 800, y = 1200))
    fakeTime += 16L
    translator.handleMouseMove(movePayload(720, 1200))
    fakeTime += 16L
    translator.handleMouseMove(movePayload(600, 1200))
    actions.completeLastDragStep()
    fakeTime += 16L
    actions.completeLastDragStep()
    fakeTime += 8L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 600, y = 1200))

    assertEquals(3, actions.continuedSegments.size)
    val flickEnd = actions.continuedSegments.last()
    assertEquals(600f to 1200f, flickEnd.from)
    assertTrue("expected leftward inertial projection, got ${flickEnd.to}", flickEnd.to.first < 600f)
    assertEquals(1200f, flickEnd.to.second)
    assertEquals(16L, flickEnd.durationMs)
    assertFalse(flickEnd.willContinue)

    // Part 2: Settled drag pausing > 60ms before release does NOT inject fling projection.
    actions.continuedSegments.clear()
    fakeTime = 2000L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 800, y = 1200))
    fakeTime += 16L
    translator.handleMouseMove(movePayload(720, 1200))
    fakeTime += 16L
    actions.completeLastDragStep()
    fakeTime += 75L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 720, y = 1200))

    assertEquals(2, actions.continuedSegments.size)
    val settledEnd = actions.continuedSegments.last()
    assertEquals(720f to 1200f, settledEnd.from)
    assertEquals(720f to 1200f, settledEnd.to)
    assertEquals(10L, settledEnd.durationMs)
    assertFalse(settledEnd.willContinue)
  }

  @Test
  fun hostInputTranslatorMapsButtonsScrollMultiTouchAndKeyboard() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1080, streamH = 2400, dispW = 1080, dispH = 2400)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // Right click UP triggers BACK; middle click UP triggers HOME.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_RIGHT, down = false, x = 500, y = 500))
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_MIDDLE, down = false, x = 500, y = 500))
    assertEquals(
      listOf(DirectStreamProtocol.SPECIAL_ANDROID_BACK, DirectStreamProtocol.SPECIAL_ANDROID_HOME),
      actions.navActions,
    )

    // Multi-touch pinch (2 contacts) streams live via continued strokes without waiting for lift.
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 200, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_DOWN, 800, 1000),
      ),
    )
    assertEquals(1, actions.touchSteps.size)
    assertEquals(2, actions.touchSteps[0].specs.size)
    assertTrue(actions.touchSteps[0].specs.all { it.willContinue && it.prevHandle == null })
    actions.completeLastTouchStep()

    fakeTime += 80L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 300, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_MOVE, 700, 1000),
      ),
    )
    assertEquals(2, actions.touchSteps.size)
    assertTrue(actions.touchSteps[1].specs.all { it.willContinue && it.prevHandle != null })
    actions.completeLastTouchStep()

    fakeTime += 40L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 320, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_UP, 680, 1000),
      ),
    )
    assertEquals(3, actions.touchSteps.size)
    assertTrue(actions.touchSteps[2].specs.all { !it.willContinue && it.prevHandle != null })
    actions.completeLastTouchStep()
    assertTrue(actions.multiTouches.isEmpty())

    // Keyboard: Shift + 'a' -> "A", Backspace, Enter.
    translator.handleKeyEvent(keyPayload(0x2A, down = true)) // Left Shift
    translator.handleKeyEvent(keyPayload(0x1E, down = true)) // 'a' -> 'A'
    translator.handleKeyEvent(keyPayload(0x2A, down = false))
    translator.handleKeyEvent(keyPayload(0x0E, down = true)) // Backspace
    translator.handleKeyEvent(keyPayload(0x1C, down = true)) // Enter
    assertEquals(listOf("A"), actions.injectedTexts)
    assertEquals(1, actions.backspaceCount)
    assertEquals(1, actions.imeEnterCount)
  }

  @Test
  fun qrMatrixGenerationProducesValidSquarePixels() {
    val matrix = AndroidHostQrGenerator.encodePixels("ldq://pair?r=phone-1&s=1.2.3.4:34880", 256)
    assertNotNull(matrix)
    assertEquals(256, matrix!!.width)
    assertEquals(256, matrix.height)
    assertEquals(256 * 256, matrix.pixels.size)
    assertTrue(matrix.pixels.any { it != -1 }) // Has dark QR modules besides white background.
  }

  @Test
  fun resolveEffectiveModeDegradesCleanlyWithoutAccessibility() {
    assertEquals(
      AndroidHostMode.REMOTE_CONTROL,
      AndroidHostCoordinator.resolveEffectiveMode(AndroidHostMode.REMOTE_CONTROL, accessibilityEnabled = true),
    )
    assertEquals(
      AndroidHostMode.VIEW_AND_GUIDE,
      AndroidHostCoordinator.resolveEffectiveMode(AndroidHostMode.REMOTE_CONTROL, accessibilityEnabled = false),
    )
    assertEquals(
      AndroidHostMode.VIEW_AND_GUIDE,
      AndroidHostCoordinator.resolveEffectiveMode(AndroidHostMode.VIEW_AND_GUIDE, accessibilityEnabled = true),
    )
  }

  @Test
  fun hostBitrateHelpersClampStartupAndApplyPaceHeadroom() {
    assertEquals(3_500_000L, computeHostInitialBitrateBps(608, 1312, 15))
    assertEquals(2_000_000L, computeHostInitialBitrateBps(608, 1312, 2))
    assertEquals(6_000_000L, computeHostInitialBitrateBps(1080, 1920, 15))
    assertEquals(9_000_000L, computeHostInitialBitrateBps(1440, 2560, 20))

    assertEquals(3_000_000L, computeEffectiveEncoderBitrateBps(3_000_000L, paceMs = 0, userMaxMbps = 15, 608, 1312))
    assertEquals(3_000_000L, computeEffectiveEncoderBitrateBps(3_000_000L, paceMs = 5, userMaxMbps = 15, 608, 1312))
    assertEquals(2_640_000L, computeEffectiveEncoderBitrateBps(3_000_000L, paceMs = 12, userMaxMbps = 15, 608, 1312))
    assertEquals(2_340_000L, computeEffectiveEncoderBitrateBps(3_000_000L, paceMs = 25, userMaxMbps = 15, 608, 1312))
    assertEquals(400_000L, computeEffectiveEncoderBitrateBps(300_000L, paceMs = 40, userMaxMbps = 15, 608, 1312))
    assertEquals(5_000_000L, computeEffectiveEncoderBitrateBps(20_000_000L, paceMs = 0, userMaxMbps = 35, 608, 1312))
    assertEquals(9_000_000L, computeEffectiveEncoderBitrateBps(20_000_000L, paceMs = 0, userMaxMbps = 35, 1080, 1920))
    assertEquals(15_000_000L, computeEffectiveEncoderBitrateBps(20_000_000L, paceMs = 0, userMaxMbps = 35, 1440, 2560))

    assertEquals(HostEncoderQpBounds(iMin = 28, iMax = 44, pMin = 24, pMax = 46), computeHostEncoderQpBounds(isHevc = true))
    assertEquals(HostEncoderQpBounds(iMin = 26, iMax = 44, pMin = 22, pMax = 46), computeHostEncoderQpBounds(isHevc = false))

    assertEquals(3_000_000L, computeFpsCompensatedBitrateBps(3_000_000L, configuredFps = 60, observedFps = 60))
    assertEquals(1_500_000L, computeFpsCompensatedBitrateBps(3_000_000L, configuredFps = 60, observedFps = 120))
    assertEquals(400_000L, computeFpsCompensatedBitrateBps(500_000L, configuredFps = 60, observedFps = 120))
  }

  @Test
  fun hostInputTranslatorSupportsCapsLockArrowsCtrlShortcutsAndNumpad() {
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions)
    translator.updateGeometry(streamW = 1080, streamH = 2400, dispW = 1080, dispH = 2400)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // CapsLock ON: 'a' -> 'A', '1' stays '1', Shift+'a' -> 'a', then CapsLock OFF: 'a' -> 'a'.
    translator.handleKeyEvent(keyPayload(0x3A, down = true))
    translator.handleKeyEvent(keyPayload(0x3A, down = false))
    translator.handleKeyEvent(keyPayload(0x1E, down = true)) // a -> A
    translator.handleKeyEvent(keyPayload(0x02, down = true)) // 1 -> 1
    translator.handleKeyEvent(keyPayload(0x2A, down = true)) // Shift down
    translator.handleKeyEvent(keyPayload(0x1E, down = true)) // Shift+a -> a
    translator.handleKeyEvent(keyPayload(0x2A, down = false))
    translator.handleKeyEvent(keyPayload(0x3A, down = true)) // CapsLock OFF
    translator.handleKeyEvent(keyPayload(0x1E, down = true)) // a -> a
    assertEquals(listOf("A", "1", "a", "a"), actions.injectedTexts)
    actions.injectedTexts.clear()

    // Arrows, Shift+Arrow, Home, End, Delete, Tab.
    translator.handleKeyEvent(keyPayload(0x4B, down = true, extended = true)) // Left
    translator.handleKeyEvent(keyPayload(0x2A, down = true))
    translator.handleKeyEvent(keyPayload(0x4D, down = true, extended = true)) // Shift+Right
    translator.handleKeyEvent(keyPayload(0x2A, down = false))
    translator.handleKeyEvent(keyPayload(0x48, down = true, extended = true)) // Up
    translator.handleKeyEvent(keyPayload(0x50, down = true, extended = true)) // Down
    translator.handleKeyEvent(keyPayload(0x47, down = true, extended = true)) // Home
    translator.handleKeyEvent(keyPayload(0x4F, down = true, extended = true)) // End
    translator.handleKeyEvent(keyPayload(0x53, down = true, extended = true)) // Delete
    translator.handleKeyEvent(keyPayload(0x0F, down = true, extended = false)) // Tab
    assertEquals(
      listOf(
        HostEditorKey.DPAD_LEFT to false,
        HostEditorKey.DPAD_RIGHT to true,
        HostEditorKey.DPAD_UP to false,
        HostEditorKey.DPAD_DOWN to false,
        HostEditorKey.MOVE_HOME to false,
        HostEditorKey.MOVE_END to false,
        HostEditorKey.FORWARD_DEL to false,
        HostEditorKey.TAB to false,
      ),
      actions.editorKeys,
    )
    actions.editorKeys.clear()

    // Ctrl+A/C/V/X/Z/Y via left & right Ctrl, without leaking text.
    translator.handleKeyEvent(keyPayload(0x1D, down = true, extended = false)) // Left Ctrl
    translator.handleKeyEvent(keyPayload(0x1E, down = true)) // A
    translator.handleKeyEvent(keyPayload(0x2E, down = true)) // C
    translator.handleKeyEvent(keyPayload(0x2F, down = true)) // V
    translator.handleKeyEvent(keyPayload(0x1D, down = false, extended = false))
    translator.handleKeyEvent(keyPayload(0x1D, down = true, extended = true)) // Right Ctrl
    translator.handleKeyEvent(keyPayload(0x2D, down = true)) // X
    translator.handleKeyEvent(keyPayload(0x2C, down = true)) // Z
    translator.handleKeyEvent(keyPayload(0x15, down = true)) // Y
    translator.handleKeyEvent(keyPayload(0x1D, down = false, extended = true))
    assertEquals(
      listOf(
        HostEditorAction.SELECT_ALL,
        HostEditorAction.COPY,
        HostEditorAction.PASTE,
        HostEditorAction.CUT,
        HostEditorAction.UNDO,
        HostEditorAction.REDO,
      ),
      actions.editorActions,
    )
    assertTrue(actions.injectedTexts.isEmpty())

    // Right Win key triggers Home.
    translator.handleKeyEvent(keyPayload(0x5C, down = true, extended = true))
    assertEquals(listOf(DirectStreamProtocol.SPECIAL_ANDROID_HOME), actions.navActions)

    // Numpad with NumLock ON and operators vs NumLock OFF navigation.
    translator.handleKeyEvent(keyPayload(0x4F, down = true, hasNumLock = true, numLockOn = true)) // '1'
    translator.handleKeyEvent(keyPayload(0x53, down = true, hasNumLock = true, numLockOn = true)) // '.'
    translator.handleKeyEvent(keyPayload(0x37, down = true)) // '*'
    translator.handleKeyEvent(keyPayload(0x4A, down = true)) // '-'
    translator.handleKeyEvent(keyPayload(0x4E, down = true)) // '+'
    translator.handleKeyEvent(keyPayload(0x35, down = true, extended = true)) // '/'
    assertEquals(listOf("1", ".", "*", "-", "+", "/"), actions.injectedTexts)

    translator.handleKeyEvent(keyPayload(0x4B, down = true, hasNumLock = true, numLockOn = false))
    translator.handleKeyEvent(keyPayload(0x47, down = true, hasNumLock = true, numLockOn = false))
    translator.handleKeyEvent(keyPayload(0x53, down = true, hasNumLock = true, numLockOn = false))
    assertEquals(
      listOf(
        HostEditorKey.DPAD_LEFT to false,
        HostEditorKey.MOVE_HOME to false,
        HostEditorKey.FORWARD_DEL to false,
      ),
      actions.editorKeys,
    )
  }

  @Test
  fun androidHostImeHelpersMatchComponentIdAndResolveEnterAction() {
    val pkg = "com.ldq.rdp"
    val cls = "com.ldq.rdp.host.AndroidHostImeService"
    assertTrue(AndroidHostImeService.matchesImeComponentId("com.ldq.rdp/.host.AndroidHostImeService", pkg, cls))
    assertTrue(AndroidHostImeService.matchesImeComponentId("com.ldq.rdp/com.ldq.rdp.host.AndroidHostImeService", pkg, cls))
    assertFalse(AndroidHostImeService.matchesImeComponentId("com.other/.host.AndroidHostImeService", pkg, cls))
    assertFalse(AndroidHostImeService.matchesImeComponentId("com.ldq.rdp/.host.OtherService", pkg, cls))
    assertFalse(AndroidHostImeService.matchesImeComponentId("", pkg, cls))
    assertFalse(AndroidHostImeService.matchesImeComponentId(null, pkg, cls))

    // WeChat default imeOptions (0x40000006 has IME_FLAG_NO_ENTER_ACTION -> null for newline).
    assertNull(AndroidHostImeService.resolveImeEnterAction(0x40000006))
    assertNull(AndroidHostImeService.resolveImeEnterAction(0))
    assertEquals(4, AndroidHostImeService.resolveImeEnterAction(4)) // IME_ACTION_SEND
    assertEquals(3, AndroidHostImeService.resolveImeEnterAction(3)) // IME_ACTION_SEARCH
  }

  @Test
  fun imeBottomInsetClearsGestureNavAndSamsungKeyboardButton() {
    // Samsung OneUI S22U (external lift = 0): reserves full 180px (48dp @ 600dpi) bottom chin.
    assertEquals(180, AndroidHostImeService.computeImeBottomInsetPx(0, 0, 180, isGestureNav = true, systemExternalLiftPx = 0, density = 3.75f))
    // Pixel / AOSP where SoftInputWindow already lifts inputView by full 144px: shrinks spacer to 6dp (18px), no double chin.
    assertEquals(18, AndroidHostImeService.computeImeBottomInsetPx(144, 60, 144, isGestureNav = true, systemExternalLiftPx = 144, density = 3.0f))
    // Partial OEM external lift (72px out of 144px): reserves exact remaining delta (72px).
    assertEquals(72, AndroidHostImeService.computeImeBottomInsetPx(0, 60, 144, isGestureNav = true, systemExternalLiftPx = 72, density = 3.0f))
    // Gesture nav with missing dimen -> falls back to 48dp floor (180px @ 600dpi).
    assertEquals(180, AndroidHostImeService.computeImeBottomInsetPx(0, 120, 0, isGestureNav = true, systemExternalLiftPx = 0, density = 3.75f))
    // 3-button nav overlapping vs non-overlapping.
    assertEquals(144, AndroidHostImeService.computeImeBottomInsetPx(144, 0, 144, isGestureNav = false, systemExternalLiftPx = 0, density = 3.0f))
    assertEquals(18, AndroidHostImeService.computeImeBottomInsetPx(0, 0, 144, isGestureNav = false, systemExternalLiftPx = 144, density = 3.0f))
  }

  @Test
  fun sanitizeCaretAndMapDisplayCaretToStreamPreserveBounds() {
    val snap = AndroidHostImeService.sanitizeCaretSnapshot(
      x = 420f,
      topY = 2620f,
      bottomY = 2710f,
      dispW = 1440,
      dispH = 3088,
    )
    assertNotNull(snap)
    assertTrue(snap!!.valid)
    assertEquals(420f, snap.x)
    assertEquals(2620f, snap.y)
    assertEquals(90f, snap.height)

    // Invalid NaN / zero display -> ignored cleanly.
    assertNull(AndroidHostImeService.sanitizeCaretSnapshot(Float.NaN, 100f, 150f, 1440, 3088))
    assertNull(AndroidHostImeService.sanitizeCaretSnapshot(100f, 100f, 150f, 0, 3088))

    // Map S22U portrait 1440x3088 display caret to 672x1440 stream space.
    val mapped = AndroidHostStreamerServer.mapDisplayCaretToStream(
      dispX = snap.x,
      dispY = snap.y,
      dispHeight = snap.height,
      dispW = 1440,
      dispH = 3088,
      streamW = 672,
      streamH = 1440,
    )
    assertNotNull(mapped)
    assertEquals(Triple(196, 1222, 42), mapped)
  }

  @Test
  fun restoreTargetImeIdPrefersSavedPreviousAndSkipsSelf() {
    val pkg = "com.ldq.rdp"
    val cls = "com.ldq.rdp.host.AndroidHostImeService"
    val samsung = "com.samsung.android.honeyboard/.service.HoneyBoardService"
    val gboard = "com.google.android.inputmethod.latin/com.android.inputmethod.latin.LatinIME"
    val ldqShort = "com.ldq.rdp/.host.AndroidHostImeService"
    val ldqFull = "com.ldq.rdp/com.ldq.rdp.host.AndroidHostImeService"

    // Preferred non-LDQ IME present in enabled list -> selects preferred even if not first.
    assertEquals(
      samsung,
      AndroidHostImeService.resolveRestoreTargetImeId(
        preferredImeId = samsung,
        enabledImeIds = listOf(ldqShort, gboard, samsung),
        packageName = pkg,
        serviceClassName = cls,
      ),
    )

    // Preferred IME disabled / absent -> falls back to first enabled non-LDQ IME.
    assertEquals(
      gboard,
      AndroidHostImeService.resolveRestoreTargetImeId(
        preferredImeId = "com.sogou.ime/.SogouIME",
        enabledImeIds = listOf(ldqShort, gboard, samsung),
        packageName = pkg,
        serviceClassName = cls,
      ),
    )

    // Preferred points to LDQ IME itself (short or full form) -> skips self cleanly.
    assertEquals(
      samsung,
      AndroidHostImeService.resolveRestoreTargetImeId(
        preferredImeId = ldqShort,
        enabledImeIds = listOf(ldqFull, samsung),
        packageName = pkg,
        serviceClassName = cls,
      ),
    )

    // Only LDQ IME enabled -> returns null cleanly.
    assertNull(
      AndroidHostImeService.resolveRestoreTargetImeId(
        preferredImeId = ldqFull,
        enabledImeIds = listOf(ldqShort, ldqFull),
        packageName = pkg,
        serviceClassName = cls,
      ),
    )

    // Empty enabled list with valid non-LDQ preferred -> returns preferred directly.
    assertEquals(
      samsung,
      AndroidHostImeService.resolveRestoreTargetImeId(
        preferredImeId = samsung,
        enabledImeIds = emptyList(),
        packageName = pkg,
        serviceClassName = cls,
      ),
    )

    assertEquals(
      "中",
      AndroidHostImeService.resolveControllerImeBadgeLabel(
        DirectStreamProtocol.HostImeState(
          mode = DirectStreamProtocol.HostImeInputMode.CHINESE,
          conversionOpen = true,
        ),
      ),
    )
    assertEquals(
      "英",
      AndroidHostImeService.resolveControllerImeBadgeLabel(
        DirectStreamProtocol.HostImeState(
          mode = DirectStreamProtocol.HostImeInputMode.ENGLISH,
        ),
      ),
    )
    assertNull(
      AndroidHostImeService.resolveControllerImeBadgeLabel(
        DirectStreamProtocol.HostImeState(
          mode = DirectStreamProtocol.HostImeInputMode.UNKNOWN,
        ),
      ),
    )
  }

  @Test
  fun hostInputTranslatorTouchDownStartsLiveHoldImmediatelyAndReleasesOnUp() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 500, 1000),
      ),
    )
    assertEquals(1, actions.touchSteps.size)
    val startSpec = actions.touchSteps[0].specs.single()
    assertNull(startSpec.prevHandle)
    assertEquals(500f to 1000f, startSpec.fromX to startSpec.fromY)
    assertEquals(500f to 1000f, startSpec.toX to startSpec.toY)
    assertTrue(startSpec.willContinue)
    assertEquals(10L, actions.touchSteps[0].durationMs)

    actions.completeLastTouchStep()
    assertEquals(1, actions.touchSteps.size)

    // Stationary MOVE updates don't spam empty strokes while holding down.
    fakeTime += 450L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 500, 1000),
      ),
    )
    assertEquals(1, actions.touchSteps.size)

    fakeTime += 50L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 500, 1000),
      ),
    )
    assertEquals(2, actions.touchSteps.size)
    val endSpec = actions.touchSteps[1].specs.single()
    assertNotNull(endSpec.prevHandle)
    assertEquals(500f to 1000f, endSpec.toX to endSpec.toY)
    assertFalse(endSpec.willContinue)
  }

  @Test
  fun hostInputTranslatorTouchSingleFingerDragAndFastFlickPreservesFling() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 800, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 720, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 600, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 8L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 600, 1200)),
    )

    assertEquals(4, actions.touchSteps.size)
    val flickEnd = actions.touchSteps.last()
    val endSpec = flickEnd.specs.single()
    assertEquals(600f to 1200f, endSpec.fromX to endSpec.fromY)
    assertTrue("expected leftward flick projection, got ${endSpec.toX}", endSpec.toX < 600f)
    assertEquals(1200f, endSpec.toY)
    assertEquals(16L, flickEnd.durationMs)
    assertFalse(endSpec.willContinue)
  }

  @Test
  fun hostInputTranslatorStaggeredTwoFingerPinchStreamsLiveAndReleasesOneByOne() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // 1. First finger lands.
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 300, 1000)),
    )
    assertEquals(1, actions.touchSteps[0].specs.size)
    assertTrue(actions.touchSteps[0].specs[0].willContinue)
    actions.completeLastTouchStep()

    // 2. Second finger joins while first stays down.
    fakeTime += 20L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 300, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_DOWN, 700, 1000),
      ),
    )
    assertEquals(2, actions.touchSteps[1].specs.size)
    assertNotNull(actions.touchSteps[1].specs[0].prevHandle)
    assertNull(actions.touchSteps[1].specs[1].prevHandle)
    assertTrue(actions.touchSteps[1].specs.all { it.willContinue })
    actions.completeLastTouchStep()

    // 3. Both fingers pinch inward.
    fakeTime += 20L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 380, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_MOVE, 620, 1000),
      ),
    )
    assertEquals(2, actions.touchSteps[2].specs.size)
    assertEquals(380f, actions.touchSteps[2].specs[0].toX)
    assertEquals(620f, actions.touchSteps[2].specs[1].toX)
    actions.completeLastTouchStep()

    // 4. Finger 1 lifts while finger 0 remains pressed.
    fakeTime += 20L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 380, 1000),
        DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_UP, 620, 1000),
      ),
    )
    assertEquals(2, actions.touchSteps[3].specs.size)
    assertTrue(actions.touchSteps[3].specs[0].willContinue)
    assertFalse(actions.touchSteps[3].specs[1].willContinue)
    actions.completeLastTouchStep()

    // 5. Finger 0 lifts last.
    fakeTime += 20L
    translator.handleTouchInput(
      touchPayload(
        DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 380, 1000),
      ),
    )
    assertEquals(1, actions.touchSteps[4].specs.size)
    assertNotNull(actions.touchSteps[4].specs[0].prevHandle)
    assertFalse(actions.touchSteps[4].specs[0].willContinue)
  }

  @Test
  fun hostInputTranslatorMouseStationaryHoldTriggersLiveLongPressBeforeRelease() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val scheduler = FakeDelayScheduler { fakeTime }
    val translator = HostInputTranslator(
      actions = actions,
      delayScheduler = scheduler,
      nowMsProvider = { fakeTime },
    )
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // 1. Hold left mouse stationary >= 220ms -> starts continued stroke immediately, then drag -> release.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 400, y = 800))
    assertTrue(actions.continuedSegments.isEmpty())

    fakeTime += HostInputTranslator.MOUSE_LONG_PRESS_HOLD_MS
    scheduler.runDueTasks()
    assertEquals(1, actions.continuedSegments.size)
    assertEquals(400f to 800f, actions.continuedSegments[0].from)
    assertEquals(400f to 800f, actions.continuedSegments[0].to)
    assertTrue(actions.continuedSegments[0].willContinue)
    actions.completeLastDragStep()

    fakeTime += 30L
    translator.handleMouseMove(movePayload(480, 800))
    assertEquals(2, actions.continuedSegments.size)
    assertEquals(400f to 800f, actions.continuedSegments[1].from)
    assertEquals(480f to 800f, actions.continuedSegments[1].to)
    actions.completeLastDragStep()

    fakeTime += 20L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 480, y = 800))
    assertEquals(3, actions.continuedSegments.size)
    assertFalse(actions.continuedSegments[2].willContinue)
    assertTrue(actions.taps.isEmpty())

    // 2. Quick click released before 220ms cancels hold timer and fires performTap cleanly.
    actions.continuedSegments.clear()
    actions.taps.clear()
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 300, y = 600))
    fakeTime += 60L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 300, y = 600))
    assertEquals(1, actions.taps.size)
    fakeTime += 300L
    scheduler.runDueTasks()
    assertTrue(actions.continuedSegments.isEmpty())

    // 3. Immediate drag before 220ms cancels hold timer and does not double-start stroke.
    actions.continuedSegments.clear()
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 200, y = 500))
    fakeTime += 20L
    translator.handleMouseMove(movePayload(260, 500))
    assertEquals(1, actions.continuedSegments.size)
    fakeTime += 250L
    scheduler.runDueTasks()
    assertEquals(1, actions.continuedSegments.size)
    actions.completeLastDragStep()
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 260, y = 500))
  }

  @Test
  fun hostInputTranslatorFastSwipeHittingRightEdgeShortensReleaseDurationToPreserveVelocity() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 750, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 860, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 980, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 2L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 999, 1200)),
    )

    val lastStep = actions.touchSteps.last()
    val endSpec = lastStep.specs.single()
    assertFalse(endSpec.willContinue)
    assertEquals(999f, endSpec.toX)
    assertTrue("expected shortened edge lift duration (<= 5ms), got ${lastStep.durationMs}", lastStep.durationMs in 2L..5L)
  }

  @Test
  fun hostInputTranslatorFastFlickAlreadyAtRightEdgeLiftsImmediately() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_DOWN, 780, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 900, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 16L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_MOVE, 999, 1200)),
    )
    actions.completeLastTouchStep()

    fakeTime += 4L
    translator.handleTouchInput(
      touchPayload(DirectStreamProtocol.TouchContact(0, DirectStreamProtocol.TOUCH_PHASE_UP, 999, 1200)),
    )

    val lastStep = actions.touchSteps.last()
    val endSpec = lastStep.specs.single()
    assertFalse(endSpec.willContinue)
    assertEquals(999f, endSpec.toX)
    assertEquals(1L, lastStep.durationMs)
  }

  @Test
  fun hostInputTranslatorMouseEdgeBoundaryUpPreservesTrailingVelocityAndQuickFlickDuration() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true)
    val translator = HostInputTranslator(actions) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // 1. Ultra-fast edge flick where intermediate move was coalesced before boundary up.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 860, y = 1200))
    fakeTime += 16L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 999, y = 1200))
    assertEquals(1, actions.strokes.size)
    assertEquals(listOf(860f to 1200f, 999f to 1200f), actions.strokes[0].first)
    assertEquals(20L, actions.strokes[0].second)

    // 2. Continued drag exiting at edge where final UP packet carries the remaining edge advance.
    actions.continuedSegments.clear()
    fakeTime = 2000L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 740, y = 1200))
    fakeTime += 10L
    translator.handleMouseMove(movePayload(860, 1200))
    actions.completeLastDragStep()
    fakeTime += 10L
    translator.handleMouseMove(movePayload(980, 1200))
    actions.completeLastDragStep()
    fakeTime += 2L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 999, y = 1200))

    val lastSeg = actions.continuedSegments.last()
    assertFalse(lastSeg.willContinue)
    assertEquals(980f to 1200f, lastSeg.from)
    assertEquals(999f to 1200f, lastSeg.to)
    assertTrue("expected shortened mouse edge lift duration (<= 5ms), got ${lastSeg.durationMs}", lastSeg.durationMs in 2L..5L)
  }

  @Test
  fun hostInputTranslatorWakesSleepingScreenOnClickAndConsumesMatchingRelease() {
    var fakeTime = 1000L
    val actions = FakeHostInputActions(controlReady = true).apply { screenInteractive = false }
    val scheduler = FakeDelayScheduler { fakeTime }
    val translator = HostInputTranslator(actions, scheduler) { fakeTime }
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // 1. Mouse move alone must not wake the screen.
    translator.handleMouseMove(movePayload(500, 900))
    assertEquals(0, actions.wakeCalls)
    assertFalse(actions.screenInteractive)

    // 2. Left click down wakes the screen and suppresses the matching move + release + long-press.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 500, y = 900))
    assertEquals(1, actions.wakeCalls)
    assertTrue(actions.screenInteractive)
    fakeTime += 40L
    translator.handleMouseMove(movePayload(650, 950))
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 650, y = 950))
    fakeTime += HostInputTranslator.MOUSE_LONG_PRESS_HOLD_MS
    scheduler.runDueTasks()
    assertTrue(actions.taps.isEmpty())
    assertTrue(actions.strokes.isEmpty())
    assertTrue(actions.continuedSegments.isEmpty())

    // 3. Subsequent click after waking dispatches normally.
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 300, y = 400))
    fakeTime += 50L
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = false, x = 300, y = 400))
    assertEquals(1, actions.taps.size)
    assertEquals(1, actions.wakeCalls)

    // 4. Right click while sleeping wakes without triggering BACK nav action.
    actions.screenInteractive = false
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_RIGHT, down = true, x = 300, y = 400))
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_RIGHT, down = false, x = 300, y = 400))
    assertEquals(2, actions.wakeCalls)
    assertTrue(actions.navActions.isEmpty())
  }

  @Test
  fun hostInputTranslatorWakesOnTouchKeyAndNavWithoutWakingOnLockOrGuideMode() {
    val actions = FakeHostInputActions(controlReady = true).apply { screenInteractive = false }
    val translator = HostInputTranslator(actions)
    translator.updateGeometry(streamW = 1000, streamH = 2000, dispW = 1000, dispH = 2000)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)

    // 1. Direct touch down wakes and suppresses move/up of the wake tap, then next touch works normally.
    translator.handleTouchInput(touchPayload(DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_DOWN, 400, 800)))
    assertEquals(1, actions.wakeCalls)
    assertTrue(actions.screenInteractive)
    translator.handleTouchInput(touchPayload(DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_MOVE, 460, 820)))
    translator.handleTouchInput(touchPayload(DirectStreamProtocol.TouchContact(1, DirectStreamProtocol.TOUCH_PHASE_UP, 460, 820)))
    assertTrue(actions.touchSteps.isEmpty())

    translator.handleTouchInput(touchPayload(DirectStreamProtocol.TouchContact(2, DirectStreamProtocol.TOUCH_PHASE_DOWN, 200, 500)))
    assertEquals(1, actions.touchSteps.size)
    actions.completeLastTouchStep()
    translator.handleTouchInput(touchPayload(DirectStreamProtocol.TouchContact(2, DirectStreamProtocol.TOUCH_PHASE_UP, 200, 500)))
    assertEquals(2, actions.touchSteps.size)

    // 2. Non-modifier key press wakes sleeping screen without injecting characters prematurely.
    actions.screenInteractive = false
    translator.handleKeyEvent(keyPayload(0x39 /* Space */, down = true))
    assertEquals(2, actions.wakeCalls)
    assertTrue(actions.injectedTexts.isEmpty())

    // 3. Home/Back wakes sleeping screen instead of blindly navigating; Lock Screen passes through without waking.
    actions.screenInteractive = false
    translator.handleSpecialAction(byteArrayOf(DirectStreamProtocol.SPECIAL_ANDROID_HOME.toByte()))
    assertEquals(3, actions.wakeCalls)
    assertTrue(actions.navActions.isEmpty())

    actions.screenInteractive = false
    translator.handleSpecialAction(byteArrayOf(DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN.toByte()))
    assertEquals(3, actions.wakeCalls)
    assertEquals(listOf(DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN), actions.navActions)

    // 4. View-and-guide mode must not wake the host screen.
    translator.setMode(AndroidHostMode.VIEW_AND_GUIDE)
    actions.screenInteractive = false
    translator.handleMouseButton(buttonPayload(HostInputTranslator.MOUSE_BTN_LEFT, down = true, x = 500, y = 900))
    assertEquals(3, actions.wakeCalls)
    assertFalse(actions.screenInteractive)
  }

  @Test
  fun caretPacketDecodesImeShownFlagAndSwitchImeAction() {
    val pktOnlyIme = DirectStreamProtocol.parseCaretPos(
      ByteBuffer.allocate(7).order(ByteOrder.BIG_ENDIAN)
        .put(DirectStreamProtocol.CARET_FLAG_IME_SHOWN.toByte())
        .putShort(0)
        .putShort(0)
        .putShort(0)
        .array(),
    )!!
    assertFalse(pktOnlyIme.valid)
    assertTrue(pktOnlyIme.imeShown)

    val pktBoth = DirectStreamProtocol.parseCaretPos(
      ByteBuffer.allocate(7).order(ByteOrder.BIG_ENDIAN)
        .put((DirectStreamProtocol.CARET_FLAG_VALID or DirectStreamProtocol.CARET_FLAG_IME_SHOWN).toByte())
        .putShort(120)
        .putShort(340)
        .putShort(42)
        .array(),
    )!!
    assertTrue(pktBoth.valid)
    assertTrue(pktBoth.imeShown)
    assertEquals(120, pktBoth.x)
    assertEquals(340, pktBoth.y)
    assertEquals(42, pktBoth.height)

    assertTrue(
      WindowFocusEvaluator.isVisibleInputMethodWindowBounds(
        isInputMethodType = true,
        left = 0,
        top = 1500,
        right = 1080,
        bottom = 2400,
        displayWidth = 1080,
        displayHeight = 2400,
      ),
    )
    assertFalse(
      WindowFocusEvaluator.isVisibleInputMethodWindowBounds(
        isInputMethodType = true,
        left = 0,
        top = 2400,
        right = 1080,
        bottom = 3200,
        displayWidth = 1080,
        displayHeight = 2400,
      ),
    )
    assertFalse(
      WindowFocusEvaluator.isVisibleInputMethodWindowBounds(
        isInputMethodType = false,
        left = 0,
        top = 1500,
        right = 1080,
        bottom = 2400,
        displayWidth = 1080,
        displayHeight = 2400,
      ),
    )

    val actions = FakeHostInputActions()
    val translator = HostInputTranslator(actions)
    translator.setMode(AndroidHostMode.REMOTE_CONTROL)
    translator.handleSpecialAction(byteArrayOf(DirectStreamProtocol.SPECIAL_ANDROID_SWITCH_IME.toByte()))
    assertEquals(1, actions.imePickerCalls)
    assertTrue(actions.navActions.isEmpty())

    translator.setMode(AndroidHostMode.VIEW_AND_GUIDE)
    translator.handleSpecialAction(byteArrayOf(DirectStreamProtocol.SPECIAL_ANDROID_SWITCH_IME.toByte()))
    assertEquals(1, actions.imePickerCalls)
    assertEquals("建议：切换输入法", actions.guideRipples.last().second)
  }

  private fun movePayload(x: Int, y: Int): ByteArray =
    ByteBuffer.allocate(4).order(ByteOrder.BIG_ENDIAN).putShort(x.toShort()).putShort(y.toShort()).array()

  private fun buttonPayload(btn: Int, down: Boolean, x: Int, y: Int): ByteArray =
    ByteBuffer.allocate(6).order(ByteOrder.BIG_ENDIAN)
      .put(btn.toByte())
      .put((if (down) 1 else 0).toByte())
      .putShort(x.toShort())
      .putShort(y.toShort())
      .array()

  private fun touchPayload(vararg contacts: DirectStreamProtocol.TouchContact): ByteArray =
    ByteBuffer.allocate(1 + contacts.size * 6).order(ByteOrder.BIG_ENDIAN).apply {
      put(contacts.size.toByte())
      contacts.forEach { c ->
        put(c.id.toByte())
        put(c.phase.toByte())
        putShort(c.x.toShort())
        putShort(c.y.toShort())
      }
    }.array()

  private fun keyPayload(
    scancode: Int,
    down: Boolean,
    extended: Boolean = false,
    hasNumLock: Boolean = false,
    numLockOn: Boolean = false,
  ): ByteArray {
    val flags = (if (down) 0x01 else 0) or
      (if (extended) 0x02 else 0) or
      (if (hasNumLock) 0x04 else 0) or
      (if (numLockOn) 0x08 else 0)
    return ByteBuffer.allocate(3).order(ByteOrder.BIG_ENDIAN)
      .putShort(scancode.toShort())
      .put(flags.toByte())
      .array()
  }
}
