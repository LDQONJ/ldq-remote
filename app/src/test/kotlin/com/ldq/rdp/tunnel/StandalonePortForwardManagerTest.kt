package com.ldq.rdp.tunnel

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.TransportMode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class StandalonePortForwardManagerTest {
  @Test
  fun resolveEndpointConfigRespectsIncludePortForwardsFlag() {
    val rules = listOf(
      PortForwardRule(
        id = "f1",
        name = "web",
        direction = PortForwardDirection.FORWARD,
        enabled = true,
        localPort = 18080,
        remotePort = 80,
      ),
    )
    val profile = ConnectionProfile(
      id = "dev-1",
      name = "Win",
      host = "127.0.0.1",
      tunnelServer = "relay.example.com",
      tunnelPort = 34880,
      tunnelRoom = "room-1",
      tunnelToken = "tok-1",
      transportMode = TransportMode.P2P_FIRST,
      portForwards = rules,
    )

    val withPf = TunnelClientManager.resolveEndpointConfig(profile, includePortForwards = true)
    assertEquals(1, withPf.portForwards.size)

    val withoutPf = TunnelClientManager.resolveEndpointConfig(profile, includePortForwards = false)
    assertTrue(withoutPf.portForwards.isEmpty())
  }

  @Test
  fun findForwardPortConflictDetectsMultiDeviceOverlapAndIgnoresReverseOrDisabled() {
    val dev1 = ConnectionProfile(
      id = "dev-1",
      name = "MacBook",
      host = "127.0.0.1",
      portForwards = listOf(
        PortForwardRule(
          id = "f1",
          direction = PortForwardDirection.FORWARD,
          enabled = true,
          localPort = 8080,
          remotePort = 80,
        ),
        PortForwardRule(
          id = "r1",
          direction = PortForwardDirection.REVERSE,
          enabled = true,
          localPort = 9000,
          remotePort = 19000,
        ),
        PortForwardRule(
          id = "f-off",
          direction = PortForwardDirection.FORWARD,
          enabled = false,
          localPort = 7070,
          remotePort = 70,
        ),
      ),
    )

    val dev2NoConflict = listOf(
      PortForwardRule(
        id = "f2",
        direction = PortForwardDirection.FORWARD,
        enabled = true,
        localPort = 7070,
        remotePort = 70,
      ),
      PortForwardRule(
        id = "f3",
        direction = PortForwardDirection.FORWARD,
        enabled = true,
        localPort = 9000,
        remotePort = 90,
      ),
    )
    assertNull(
      StandalonePortForwardManager.findForwardPortConflict(
        excludeProfileId = "dev-2",
        rules = dev2NoConflict,
        activeProfiles = listOf(dev1 to false),
      ),
    )

    val dev2Overlap = listOf(
      PortForwardRule(
        id = "f-dup",
        direction = PortForwardDirection.FORWARD,
        enabled = true,
        localPort = 8080,
        remotePort = 8081,
      ),
    )
    val err = StandalonePortForwardManager.findForwardPortConflict(
      excludeProfileId = "dev-2",
      rules = dev2Overlap,
      activeProfiles = listOf(dev1 to false),
    )
    assertNotNull(err)
    assertTrue(err!!.contains("8080"))
    assertTrue(err.contains("MacBook"))

    // Updating the same device (dev-1) must not conflict with itself.
    assertNull(
      StandalonePortForwardManager.findForwardPortConflict(
        excludeProfileId = "dev-1",
        rules = dev2Overlap,
        activeProfiles = listOf(dev1 to false),
      ),
    )
  }

  @Test
  fun persistedProfileIdsPreserveOrderAndDeduplicateAndHandleBadJson() {
    val encoded = StandalonePortForwardManager.encodePersistedProfileIds(
      listOf(" dev-2 ", "", "dev-1", "dev-2", "   ", "dev-3"),
    )
    assertEquals(
      listOf("dev-2", "dev-1", "dev-3"),
      StandalonePortForwardManager.decodePersistedProfileIds(encoded),
    )
    assertTrue(StandalonePortForwardManager.decodePersistedProfileIds(null).isEmpty())
    assertTrue(StandalonePortForwardManager.decodePersistedProfileIds("").isEmpty())
    assertTrue(StandalonePortForwardManager.decodePersistedProfileIds("{not-json").isEmpty())
    assertEquals(
      listOf("a", "b"),
      StandalonePortForwardManager.decodePersistedProfileIds("[\"a\", \"\", \"a\", \" b \"]"),
    )
  }
}
