package com.ldq.rdp.tunnel

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import java.net.Inet4Address
import java.net.Inet6Address
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean

data class WifiAddressInput(
  val ipv4Address: Inet4Address,
  val prefixLength: Int,
)

data class WifiNetworkHint(
  val networkHandle: Long = 0L,
  val localIPv4s: List<String> = emptyList(),
  val broadcastIPv4s: List<String> = emptyList(),
  val subnets: List<String> = emptyList(),
  val localIPv6s: List<String> = emptyList(),
) {
  fun toJson(): String {
    if (
      networkHandle == 0L &&
      localIPv4s.isEmpty() &&
      broadcastIPv4s.isEmpty() &&
      subnets.isEmpty() &&
      localIPv6s.isEmpty()
    ) {
      return "{}"
    }
    return buildString {
      append("{")
      append(""""networkHandle":$networkHandle""")
      if (localIPv4s.isNotEmpty()) {
        append(""","localIPv4s":[""")
        append(localIPv4s.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append("]")
      }
      if (broadcastIPv4s.isNotEmpty()) {
        append(""","broadcastIPv4s":[""")
        append(broadcastIPv4s.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append("]")
      }
      if (subnets.isNotEmpty()) {
        append(""","subnets":[""")
        append(subnets.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append("]")
      }
      if (localIPv6s.isNotEmpty()) {
        append(""","localIPv6s":[""")
        append(localIPv6s.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append("]")
      }
      append("}")
    }
  }
}

/**
 * Tracks the active physical Wi-Fi [Network] independently of any VPN TUN interface so native Go sockets
 * can bind to its `networkHandle` via `android_setsocknetwork` and discover LAN subnets even when
 * Android SELinux blocks `net.Interfaces()` or a VPN overrides the default route table.
 */
object AndroidWifiNetworkHelper {
  @Volatile private var appContext: Context? = null
  private val registered = AtomicBoolean(false)
  private val wifiNetworks = ConcurrentHashMap<Long, Network>()

  fun register(context: Context) {
    val appCtx = context.applicationContext ?: context
    appContext = appCtx
    if (!registered.compareAndSet(false, true)) {
      return
    }
    val cm = appCtx.getSystemService(ConnectivityManager::class.java) ?: return
    val request = NetworkRequest.Builder()
      .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
      .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
      .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
      .build()
    try {
      cm.registerNetworkCallback(
        request,
        object : ConnectivityManager.NetworkCallback() {
          override fun onAvailable(network: Network) {
            wifiNetworks[network.networkHandle] = network
            runCatching {
              android.util.Log.i("LdqWifiHint", "Wi-Fi available handle=${network.networkHandle}")
            }
          }

          override fun onLost(network: Network) {
            wifiNetworks.remove(network.networkHandle)
          }
        },
      )
    } catch (_: Throwable) {
      registered.set(false)
    }
  }

  fun snapshotHint(): WifiNetworkHint {
    val ctx = appContext ?: return WifiNetworkHint()
    val cm = ctx.getSystemService(ConnectivityManager::class.java) ?: return WifiNetworkHint()

    val candidates = LinkedHashMap<Long, Network>()
    for ((handle, net) in wifiNetworks) {
      candidates[handle] = net
    }
    if (candidates.isEmpty()) {
      @Suppress("DEPRECATION")
      for (net in cm.allNetworks) {
        candidates[net.networkHandle] = net
      }
    }

    var fallbackHint: WifiNetworkHint? = null
    for (net in candidates.values) {
      val caps = runCatching { cm.getNetworkCapabilities(net) }.getOrNull() ?: continue
      if (!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
        caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
      ) {
        continue
      }
      val lp = runCatching { cm.getLinkProperties(net) }.getOrNull() ?: continue
      val hint = buildHintFromLinkProperties(net.networkHandle, lp)
      if (hint.localIPv4s.isNotEmpty() || hint.broadcastIPv4s.isNotEmpty()) {
        return hint
      }
      if (fallbackHint == null && (hint.networkHandle != 0L || hint.localIPv6s.isNotEmpty())) {
        fallbackHint = hint
      }
    }
    return fallbackHint ?: WifiNetworkHint()
  }

  fun snapshotHintJson(): String = snapshotHint().toJson()

  internal fun buildHintFromLinkProperties(networkHandle: Long, lp: LinkProperties): WifiNetworkHint {
    val v4Inputs = ArrayList<WifiAddressInput>(lp.linkAddresses.size)
    val v6Addrs = ArrayList<Inet6Address>(lp.linkAddresses.size)
    for (la in lp.linkAddresses) {
      val addr = la.address ?: continue
      when (addr) {
        is Inet4Address -> v4Inputs.add(WifiAddressInput(addr, la.prefixLength))
        is Inet6Address -> v6Addrs.add(addr)
      }
    }
    return buildHintFromAddresses(networkHandle, v4Inputs, v6Addrs)
  }

  internal fun buildHintFromAddresses(
    networkHandle: Long,
    ipv4Inputs: List<WifiAddressInput>,
    ipv6Addresses: List<Inet6Address> = emptyList(),
  ): WifiNetworkHint {
    val localIPv4s = LinkedHashSet<String>()
    val broadcastIPv4s = LinkedHashSet<String>()
    val subnets = LinkedHashSet<String>()
    for (input in ipv4Inputs) {
      if (!isUsableLanIPv4(input.ipv4Address)) continue
      val host = input.ipv4Address.hostAddress ?: continue
      localIPv4s.add(host)
      val prefix = input.prefixLength
      if (prefix in 1..30) {
        computeDirectedBroadcast(input.ipv4Address, prefix)?.let { broadcastIPv4s.add(it) }
        computeNetworkCidr(input.ipv4Address, prefix)?.let { subnets.add(it) }
      }
    }
    val localIPv6s = LinkedHashSet<String>()
    for (v6 in ipv6Addresses) {
      if (!isUsableGlobalIPv6(v6)) continue
      v6.hostAddress?.substringBefore('%')?.takeIf { it.isNotBlank() }?.let { localIPv6s.add(it) }
    }
    return WifiNetworkHint(
      networkHandle = networkHandle,
      localIPv4s = localIPv4s.toList(),
      broadcastIPv4s = broadcastIPv4s.toList(),
      subnets = subnets.toList(),
      localIPv6s = localIPv6s.toList(),
    )
  }

  internal fun isUsableLanIPv4(ip: Inet4Address): Boolean {
    if (ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isMulticastAddress || ip.isAnyLocalAddress) {
      return false
    }
    val b = ip.address
    val b0 = b[0].toInt() and 0xFF
    val b1 = b[1].toInt() and 0xFF
    // Clash/Mihomo Fake-IP ranges (28.0.0.0/8, 198.18.0.0/15) & broadcast
    if (b0 == 28 || (b0 == 198 && (b1 == 18 || b1 == 19))) {
      return false
    }
    if (b0 == 255 && b1 == 255 && (b[2].toInt() and 0xFF) == 255 && (b[3].toInt() and 0xFF) == 255) {
      return false
    }
    return true
  }

  internal fun isUsableGlobalIPv6(ip: Inet6Address): Boolean {
    if (ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isMulticastAddress || ip.isAnyLocalAddress || ip.isSiteLocalAddress) {
      return false
    }
    val b = ip.address
    val b0 = b[0].toInt() and 0xFF
    val b1 = b[1].toInt() and 0xFF
    val b2 = b[2].toInt() and 0xFF
    val b3 = b[3].toInt() and 0xFF
    // Exclude ULA (fc00::/7), Teredo (2001:0000::/32), and 6to4 (2002::/16)
    if ((b0 and 0xFE) == 0xFC) return false
    if (b0 == 0x20 && b1 == 0x01 && b2 == 0x00 && b3 == 0x00) return false
    if (b0 == 0x20 && b1 == 0x02) return false
    return (b0 and 0xE0) == 0x20
  }

  internal fun computeDirectedBroadcast(ip: Inet4Address, prefixLength: Int): String? {
    if (prefixLength !in 1..30) return null
    val ipInt = ipv4BytesToInt(ip.address)
    val mask = (-1) shl (32 - prefixLength)
    return formatIpv4Int(ipInt or mask.inv())
  }

  internal fun computeNetworkCidr(ip: Inet4Address, prefixLength: Int): String? {
    if (prefixLength !in 1..30) return null
    val ipInt = ipv4BytesToInt(ip.address)
    val mask = (-1) shl (32 - prefixLength)
    return "${formatIpv4Int(ipInt and mask)}/$prefixLength"
  }

  private fun ipv4BytesToInt(b: ByteArray): Int =
    ((b[0].toInt() and 0xFF) shl 24) or
      ((b[1].toInt() and 0xFF) shl 16) or
      ((b[2].toInt() and 0xFF) shl 8) or
      (b[3].toInt() and 0xFF)

  private fun formatIpv4Int(v: Int): String =
    "${(v ushr 24) and 0xFF}.${(v ushr 16) and 0xFF}.${(v ushr 8) and 0xFF}.${v and 0xFF}"
}
