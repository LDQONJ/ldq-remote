package com.ldq.rdp.tunnel

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean

data class WifiAddressInput(
  val ipv4Address: Inet4Address,
  val prefixLength: Int,
)

data class VpnRouteInput(
  val destinationAddress: InetAddress?,
  val prefixLength: Int,
  val isDefaultRoute: Boolean = false,
)

data class VpnNetworkHint(
  val networkHandle: Long = 0L,
  val interfaceName: String = "",
  val localIPv4s: List<String> = emptyList(),
  val subnets: List<String> = emptyList(),
  val hostRoutes: List<String> = emptyList(),
  val localIPv6s: List<String> = emptyList(),
  val dnsServers: List<String> = emptyList(),
  val hasDefaultRoute: Boolean = false,
  val hasFakeIp: Boolean = false,
) {
  fun toJson(): String {
    if (
      networkHandle == 0L &&
      interfaceName.isBlank() &&
      localIPv4s.isEmpty() &&
      subnets.isEmpty() &&
      hostRoutes.isEmpty() &&
      localIPv6s.isEmpty() &&
      dnsServers.isEmpty() &&
      !hasDefaultRoute &&
      !hasFakeIp
    ) {
      return "{}"
    }
    return buildString {
      append('{')
      append("\"networkHandle\":").append(networkHandle)
      if (interfaceName.isNotBlank()) {
        append(",\"interfaceName\":").append(TunnelClientManager.quoteJson(interfaceName.trim()))
      }
      if (localIPv4s.isNotEmpty()) {
        append(",\"localIPv4s\":[")
        append(localIPv4s.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append(']')
      }
      if (subnets.isNotEmpty()) {
        append(",\"subnets\":[")
        append(subnets.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append(']')
      }
      if (hostRoutes.isNotEmpty()) {
        append(",\"hostRoutes\":[")
        append(hostRoutes.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append(']')
      }
      if (localIPv6s.isNotEmpty()) {
        append(",\"localIPv6s\":[")
        append(localIPv6s.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append(']')
      }
      if (dnsServers.isNotEmpty()) {
        append(",\"dnsServers\":[")
        append(dnsServers.joinToString(",") { TunnelClientManager.quoteJson(it) })
        append(']')
      }
      if (hasDefaultRoute) {
        append(",\"hasDefaultRoute\":true")
      }
      if (hasFakeIp) {
        append(",\"hasFakeIp\":true")
      }
      append('}')
    }
  }
}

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
    AndroidVpnNetworkHelper.register(appCtx)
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

/**
 * Tracks active Android `TRANSPORT_VPN` networks and pushes sanitized interface/route/DNS hints
 * to Go so overlay mesh tools (EasyTier / WireGuard / Tailscale) work alongside physical Wi-Fi
 * while filtering proxy Fake-IP ranges (e.g. 198.18.0.0/15).
 */
object AndroidVpnNetworkHelper {
  @Volatile private var appContext: Context? = null
  private val registered = AtomicBoolean(false)
  private val vpnNetworks = ConcurrentHashMap<Long, Network>()
  private val overlayDiscoveryEnabled = AtomicBoolean(true)

  fun isOverlayDiscoveryEnabled(): Boolean = overlayDiscoveryEnabled.get()

  fun setOverlayDiscoveryEnabled(enabled: Boolean) {
    overlayDiscoveryEnabled.set(enabled)
    NativeTunnel.setOverlayDiscoveryEnabled(enabled)
  }

  fun register(context: Context) {
    val appCtx = context.applicationContext ?: context
    appContext = appCtx
    if (!registered.compareAndSet(false, true)) {
      return
    }
    val cm = appCtx.getSystemService(ConnectivityManager::class.java) ?: run {
      registered.set(false)
      return
    }
    val request = NetworkRequest.Builder()
      .addTransportType(NetworkCapabilities.TRANSPORT_VPN)
      .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
      .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
      .build()
    try {
      cm.registerNetworkCallback(
        request,
        object : ConnectivityManager.NetworkCallback() {
          override fun onAvailable(network: Network) {
            vpnNetworks[network.networkHandle] = network
            pushCurrentHintSafe()
          }

          override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
            vpnNetworks[network.networkHandle] = network
            pushCurrentHintSafe()
          }

          override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
            if (networkCapabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
              vpnNetworks[network.networkHandle] = network
              pushCurrentHintSafe()
            } else {
              if (vpnNetworks.remove(network.networkHandle) != null) {
                pushCurrentHintSafe()
              }
            }
          }

          override fun onLost(network: Network) {
            vpnNetworks.remove(network.networkHandle)
            pushCurrentHintSafe()
          }
        },
      )
      pushCurrentHintSafe()
    } catch (_: Throwable) {
      registered.set(false)
    }
  }

  private fun pushCurrentHintSafe() {
    runCatching {
      NativeTunnel.setVpnNetworkHintJson(snapshotHintJson())
    }
  }

  fun snapshotHint(): VpnNetworkHint {
    val ctx = appContext ?: return VpnNetworkHint()
    val cm = ctx.getSystemService(ConnectivityManager::class.java) ?: return VpnNetworkHint()

    val candidates = LinkedHashMap<Long, Network>()
    for ((handle, net) in vpnNetworks) {
      candidates[handle] = net
    }
    if (candidates.isEmpty()) {
      @Suppress("DEPRECATION")
      for (net in cm.allNetworks) {
        candidates[net.networkHandle] = net
      }
    }

    var fallbackHint: VpnNetworkHint? = null
    for (net in candidates.values) {
      val caps = runCatching { cm.getNetworkCapabilities(net) }.getOrNull() ?: continue
      if (!caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
        continue
      }
      val lp = runCatching { cm.getLinkProperties(net) }.getOrNull() ?: continue
      val hint = buildHintFromLinkProperties(net.networkHandle, lp)
      if (hint.localIPv4s.isNotEmpty() || hint.localIPv6s.isNotEmpty() || hint.hostRoutes.isNotEmpty()) {
        return hint
      }
      if (fallbackHint == null && hint.networkHandle != 0L) {
        fallbackHint = hint
      }
    }
    return fallbackHint ?: VpnNetworkHint()
  }

  fun snapshotHintJson(): String = snapshotHint().toJson()

  internal fun buildHintFromLinkProperties(networkHandle: Long, lp: LinkProperties): VpnNetworkHint {
    val v4Inputs = ArrayList<WifiAddressInput>(lp.linkAddresses.size)
    val v6Addrs = ArrayList<Inet6Address>(lp.linkAddresses.size)
    for (la in lp.linkAddresses) {
      val addr = la.address ?: continue
      when (addr) {
        is Inet4Address -> v4Inputs.add(WifiAddressInput(addr, la.prefixLength))
        is Inet6Address -> v6Addrs.add(addr)
      }
    }
    val routeInputs = lp.routes.map { r ->
      val dest = runCatching { r.destination }.getOrNull()
      val isDef = runCatching { r.isDefaultRoute }.getOrDefault(false)
      VpnRouteInput(
        destinationAddress = dest?.address,
        prefixLength = dest?.prefixLength ?: -1,
        isDefaultRoute = isDef,
      )
    }
    return extractVpnNetworkHint(
      networkHandle = networkHandle,
      interfaceName = lp.interfaceName.orEmpty(),
      ipv4Inputs = v4Inputs,
      ipv6Addresses = v6Addrs,
      routes = routeInputs,
      dnsAddresses = lp.dnsServers.orEmpty(),
    )
  }

  internal fun extractVpnNetworkHint(
    networkHandle: Long,
    interfaceName: String = "",
    ipv4Inputs: List<WifiAddressInput> = emptyList(),
    ipv6Addresses: List<Inet6Address> = emptyList(),
    routes: List<VpnRouteInput> = emptyList(),
    dnsAddresses: List<InetAddress> = emptyList(),
  ): VpnNetworkHint {
    val localIPv4s = LinkedHashSet<String>()
    val subnets = LinkedHashSet<String>()
    val hostRoutes = LinkedHashSet<String>()
    val localIPv6s = LinkedHashSet<String>()
    val dnsServers = LinkedHashSet<String>()
    var hasDefaultRoute = false
    var hasFakeIp = false

    for (input in ipv4Inputs) {
      if (isFakeIpV4(input.ipv4Address)) {
        hasFakeIp = true
      }
      if (!AndroidWifiNetworkHelper.isUsableLanIPv4(input.ipv4Address)) continue
      val host = input.ipv4Address.hostAddress ?: continue
      localIPv4s.add(host)
      if (input.prefixLength in 2..30 && isOverlayCandidateRouteIPv4(input.ipv4Address)) {
        AndroidWifiNetworkHelper.computeNetworkCidr(input.ipv4Address, input.prefixLength)?.let { subnets.add(it) }
      }
    }

    for (v6 in ipv6Addresses) {
      if (isFakeIpV6(v6)) {
        hasFakeIp = true
      }
      if (!isUsableVpnIPv6(v6)) continue
      cleanIPv6String(v6)?.let { localIPv6s.add(it) }
    }

    for (route in routes) {
      val addr = route.destinationAddress
      if (route.isDefaultRoute || (route.prefixLength == 0 && (addr == null || addr.isAnyLocalAddress))) {
        hasDefaultRoute = true
        continue
      }
      when (addr) {
        is Inet4Address -> {
          if (isFakeIpV4(addr)) {
            hasFakeIp = true
          }
          if (route.prefixLength <= 1) continue
          if (!isOverlayCandidateRouteIPv4(addr)) continue
          if (route.prefixLength == 32) {
            addr.hostAddress?.takeIf { it.isNotBlank() }?.let { hostRoutes.add(it) }
          } else if (route.prefixLength in 2..30) {
            AndroidWifiNetworkHelper.computeNetworkCidr(addr, route.prefixLength)?.let { subnets.add(it) }
          }
        }
        is Inet6Address -> {
          if (isFakeIpV6(addr)) {
            hasFakeIp = true
          }
          if (route.prefixLength <= 1) continue
          if (!isUniqueLocalV6(addr) || isFakeIpV6(addr)) continue
          if (route.prefixLength == 128) {
            cleanIPv6String(addr)?.let { hostRoutes.add(it) }
          } else if (route.prefixLength in 2..127) {
            computeNetworkCidrV6(addr, route.prefixLength)?.let { subnets.add(it) }
          }
        }
      }
    }

    for (dns in dnsAddresses) {
      when (dns) {
        is Inet4Address -> {
          if (isFakeIpV4(dns)) {
            hasFakeIp = true
          }
          if (AndroidWifiNetworkHelper.isUsableLanIPv4(dns)) {
            dns.hostAddress?.takeIf { it.isNotBlank() }?.let { dnsServers.add(it) }
          }
        }
        is Inet6Address -> {
          if (isFakeIpV6(dns)) {
            hasFakeIp = true
          }
          if (isUsableVpnIPv6(dns)) {
            cleanIPv6String(dns)?.let { dnsServers.add(it) }
          }
        }
      }
    }

    return VpnNetworkHint(
      networkHandle = networkHandle,
      interfaceName = interfaceName.trim(),
      localIPv4s = localIPv4s.toList(),
      subnets = subnets.toList(),
      hostRoutes = hostRoutes.toList(),
      localIPv6s = localIPv6s.toList(),
      dnsServers = dnsServers.toList(),
      hasDefaultRoute = hasDefaultRoute,
      hasFakeIp = hasFakeIp,
    )
  }

  internal fun isOverlayCandidateRouteIPv4(ip: Inet4Address): Boolean {
    if (!AndroidWifiNetworkHelper.isUsableLanIPv4(ip)) return false
    if (ip.isSiteLocalAddress) return true
    val b = ip.address
    val b0 = b[0].toInt() and 0xFF
    val b1 = b[1].toInt() and 0xFF
    return b0 == 100 && (b1 and 0xC0) == 64
  }

  internal fun isUniqueLocalV6(ip: Inet6Address): Boolean {
    if (ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isMulticastAddress || ip.isAnyLocalAddress || ip.isSiteLocalAddress) {
      return false
    }
    return (ip.address[0].toInt() and 0xFE) == 0xFC
  }

  internal fun isFakeIpV4(ip: Inet4Address): Boolean {
    val b = ip.address
    val b0 = b[0].toInt() and 0xFF
    val b1 = b[1].toInt() and 0xFF
    return b0 == 28 || (b0 == 198 && (b1 == 18 || b1 == 19))
  }

  internal fun isFakeIpV6(ip: Inet6Address): Boolean {
    val b = ip.address
    // Clash / Mihomo / FlClash / sing-box default IPv6 TUN & Fake-IP ULA range (fdfe:dcba:9876::/48).
    return (b[0].toInt() and 0xFF) == 0xFD &&
      (b[1].toInt() and 0xFF) == 0xFE &&
      (b[2].toInt() and 0xFF) == 0xDC &&
      (b[3].toInt() and 0xFF) == 0xBA &&
      (b[4].toInt() and 0xFF) == 0x98 &&
      (b[5].toInt() and 0xFF) == 0x76
  }

  internal fun isUsableVpnIPv6(ip: Inet6Address): Boolean {
    if (ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isMulticastAddress || ip.isAnyLocalAddress || ip.isSiteLocalAddress) {
      return false
    }
    if (isFakeIpV6(ip)) {
      return false
    }
    val b = ip.address
    val b0 = b[0].toInt() and 0xFF
    if ((b0 and 0xFE) == 0xFC) {
      // Unique Local IPv6 (fc00::/7), including Tailscale fd7a:115c:a1e0::/48
      return true
    }
    return AndroidWifiNetworkHelper.isUsableGlobalIPv6(ip)
  }

  private fun cleanIPv6String(ip: Inet6Address): String? =
    ip.hostAddress?.substringBefore('%')?.trim()?.takeIf { it.isNotBlank() }

  internal fun computeNetworkCidrV6(ip: Inet6Address, prefixLength: Int): String? {
    if (prefixLength !in 1..127) return null
    val bytes = ip.address.copyOf()
    val fullBytes = prefixLength / 8
    val remBits = prefixLength % 8
    if (fullBytes < 16) {
      if (remBits > 0) {
        val mask = (0xFF shl (8 - remBits)) and 0xFF
        bytes[fullBytes] = (bytes[fullBytes].toInt() and mask).toByte()
        for (i in (fullBytes + 1) until 16) {
          bytes[i] = 0
        }
      } else {
        for (i in fullBytes until 16) {
          bytes[i] = 0
        }
      }
    }
    val masked = runCatching { InetAddress.getByAddress(bytes) as? Inet6Address }.getOrNull() ?: return null
    val str = cleanIPv6String(masked) ?: return null
    return "$str/$prefixLength"
  }
}

/**
 * Tracks cellular and metered Wi-Fi hotspot detection so tunnel dials avoid unnecessary
 * aggressive UDP scanning on mobile data or Android-metered hotspots (which report TRANSPORT_WIFI
 * with NET_CAPABILITY_NOT_METERED cleared).
 */
object AndroidNetworkPolicy {
  const val MODE_AUTO = "auto"
  const val MODE_ON = "on"
  const val MODE_OFF = "off"

  @Volatile
  private var appContextRef: Context? = null

  @Volatile
  private var meteredMode: String = MODE_AUTO

  fun normalizeMode(raw: String?): String = when (raw?.trim()?.lowercase()) {
    MODE_ON, "true", "always", "1" -> MODE_ON
    MODE_OFF, "false", "never", "0" -> MODE_OFF
    else -> MODE_AUTO
  }

  fun init(context: Context) {
    appContextRef = context.applicationContext
  }

  fun setMeteredMode(mode: String) {
    meteredMode = normalizeMode(mode)
  }

  fun getMeteredMode(): String = meteredMode

  fun isActiveNetworkMetered(context: Context): Boolean {
    val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return false
    val active = cm.activeNetwork ?: return false
    val caps = cm.getNetworkCapabilities(active) ?: return cm.isActiveNetworkMetered
    if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)) {
      return true
    }
    return !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
  }

  fun isEffectiveMetered(context: Context? = null): Boolean = when (meteredMode) {
    MODE_ON -> true
    MODE_OFF -> false
    else -> {
      val ctx = context ?: appContextRef
      if (ctx != null) runCatching { isActiveNetworkMetered(ctx) }.getOrDefault(false) else false
    }
  }
}
