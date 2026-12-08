package com.ldq.rdp.host

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.HostTrustedClient
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class UnifiedDeviceListTest {

  @Test
  fun matchesByPeerClientFpAndPeerHostFpSeparatesLegacyAndFlagsControlDenied() {
    val cliA = "00000000000000000000000000000000000000000000000000000000000000A1"
    val hostA = "00000000000000000000000000000000000000000000000000000000000000B1"
    val cliB = "00000000000000000000000000000000000000000000000000000000000000A2"
    val hostB = "00000000000000000000000000000000000000000000000000000000000000B2"
    val cliLegacy = "00000000000000000000000000000000000000000000000000000000000000C3"

    val profByCli = ConnectionProfile(
      id = "p-cli",
      name = "Workstation A",
      host = "",
      peerCertFingerprint = hostA,
      peerClientFingerprint = cliA,
    )
    val profFallbackHost = ConnectionProfile(
      id = "p-fallback",
      name = "MacBook B",
      host = "",
      peerCertFingerprint = hostB,
      peerClientFingerprint = "",
    )
    val profUnmatched = ConnectionProfile(
      id = "p-live",
      name = "Cloud PC",
      host = "",
    )

    val trusted = listOf(
      HostTrustedClient(
        fingerprint = cliA,
        name = "Workstation A",
        controlDenied = true,
        peerHostFingerprint = "",
      ),
      HostTrustedClient(
        fingerprint = cliB,
        name = "MacBook B",
        controlDenied = false,
        peerHostFingerprint = hostB,
      ),
      HostTrustedClient(
        fingerprint = cliLegacy,
        name = "Legacy Tablet",
        controlDenied = false,
      ),
    )

    val statuses = mapOf(
      "p-cli" to HostProbeStatus(
        profileId = "p-cli",
        online = true,
        probed = true,
        controlDenied = true,
      ),
      "p-fallback" to HostProbeStatus(
        profileId = "p-fallback",
        online = false,
        probed = true,
        controlDenied = true,
      ),
      "p-live" to HostProbeStatus(
        profileId = "p-live",
        online = true,
        probed = true,
        controlDenied = true,
      ),
    )

    val vm = buildUnifiedAndroidDevices(
      profiles = listOf(profByCli, profFallbackHost, profUnmatched),
      hostStatuses = statuses,
      activeSessionProfileId = "p-live",
      hasActiveSession = true,
      trustedClients = trusted,
    )

    assertEquals(3, vm.devices.size)
    assertEquals(cliA, vm.devices[0].matchedClient?.fingerprint)
    assertTrue(vm.devices[0].peerControlDenied)

    assertEquals(cliB, vm.devices[1].matchedClient?.fingerprint)
    assertFalse(vm.devices[1].peerControlDenied)

    assertNull(vm.devices[2].matchedClient)
    assertFalse(vm.devices[2].peerControlDenied)

    assertEquals(1, vm.legacyTrustedClients.size)
    assertEquals(cliLegacy, vm.legacyTrustedClients[0].fingerprint)

    val allRows = buildAndroidHostClientsViewModel(
      controllers = emptyList(),
      trustedClients = trusted,
    ).trustedRows
    val filteredLegacyRows = filterUnmergedHostTrustedRows(
      trustedRows = allRows,
      profiles = listOf(profByCli, profFallbackHost, profUnmatched),
    )
    assertEquals(listOf(cliLegacy), filteredLegacyRows.map { it.client.fingerprint })

    val multiVm = buildUnifiedAndroidDevices(
      profiles = listOf(profByCli, profFallbackHost, profUnmatched),
      hostStatuses = statuses,
      activeSessionProfileId = null,
      hasActiveSession = true,
      trustedClients = trusted,
      activeSessionProfileIds = setOf("p-cli", "p-live"),
    )
    assertTrue(multiVm.devices[0].isLiveSession)
    assertFalse(multiVm.devices[1].isLiveSession)
    assertTrue(multiVm.devices[2].isLiveSession)
  }
}
