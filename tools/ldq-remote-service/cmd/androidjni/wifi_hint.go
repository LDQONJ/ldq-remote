//go:build android && cgo

package main

/*
#include <jni.h>
*/
import "C"

import tunnel "com.ldq/ldq-tunnel"

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetWifiNetworkHintJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetWifiNetworkHintJson(env *C.JNIEnv, cls C.jclass, jhint C.jstring) {
	_ = cls
	_ = tunnel.SetAndroidWifiHintJson(fromJString(env, jhint))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetVpnNetworkHintJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetVpnNetworkHintJson(env *C.JNIEnv, cls C.jclass, jhint C.jstring) {
	_ = cls
	_ = tunnel.SetAndroidVpnHintJson(fromJString(env, jhint))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetOverlayDiscoveryEnabled
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetOverlayDiscoveryEnabled(env *C.JNIEnv, cls C.jclass, jenabled C.jboolean) {
	_ = cls
	tunnel.SetOverlayDiscoveryEnabled(jenabled != 0)
}
