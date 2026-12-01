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
