import test from "node:test";
import assert from "node:assert/strict";
import { computeAndroidVersionCode, mergeUpdateManifest, parseSha256Sums } from "./build-manifest.mjs";

const REPO = "LDQONJ/ldq-remote";

test("computeAndroidVersionCode calculates major*10000 + minor*100 + patch", () => {
  assert.equal(computeAndroidVersionCode("v0.1.0"), 100);
  assert.equal(computeAndroidVersionCode("0.2.15-beta.1"), 215);
  assert.equal(computeAndroidVersionCode("1.4.2"), 10402);
});

test("mergeUpdateManifest builds full multi-platform release and prefers signed APK", () => {
  const sums = [
    "1111111111111111111111111111111111111111111111111111111111111111  ldq-remote-v0.2.0-windows-amd64-setup.exe",
    "2222222222222222222222222222222222222222222222222222222222222222  ldq-remote-v0.2.0-windows-amd64-portable.zip",
    "3333333333333333333333333333333333333333333333333333333333333333  ldq-remote-v0.2.0-windows-arm64-setup.exe",
    "4444444444444444444444444444444444444444444444444444444444444444  ldq-remote-v0.2.0-android-arm64.apk",
    "5555555555555555555555555555555555555555555555555555555555555555  ldq-remote-v0.2.0-android-arm64-debug.apk",
    "6666666666666666666666666666666666666666666666666666666666666666  ldq-remote-relay-v0.2.0-linux-amd64",
    "7777777777777777777777777777777777777777777777777777777777777777  ldq-remote-relay-v0.2.0-linux-arm64",
  ].join("\n");

  const parsedMap = parseSha256Sums(sums);
  assert.equal(parsedMap.size, 7);

  const manifest = mergeUpdateManifest({
    repo: REPO,
    tag: "v0.2.0",
    component: "all",
    semver: "0.2.0",
    publishedAt: "2026-11-30T08:00:00Z",
    notes: "Full release notes",
    sha256SumsText: sums,
    assetSizes: {
      "ldq-remote-v0.2.0-windows-amd64-setup.exe": 123456,
      "ldq-remote-v0.2.0-android-arm64.apk": 987654,
    },
  });

  assert.equal(manifest.windows.amd64.version, "0.2.0");
  assert.equal(manifest.windows.amd64.setup.size, 123456);
  assert.equal(manifest.windows.arm64.setup.name, "ldq-remote-v0.2.0-windows-arm64-setup.exe");
  assert.equal(manifest.android.arm64.apk.name, "ldq-remote-v0.2.0-android-arm64.apk");
  assert.equal(manifest.android.arm64.versionCode, 200);
  assert.equal(manifest.relay.linuxAmd64.name, "ldq-remote-relay-v0.2.0-linux-amd64");
  assert.equal(manifest.relay.linuxArm64.name, "ldq-remote-relay-v0.2.0-linux-arm64");
});

test("single-component releases update only target platform and preserve others", () => {
  const baseline = mergeUpdateManifest({
    repo: REPO,
    tag: "v0.2.0",
    component: "all",
    semver: "0.2.0",
    publishedAt: "2026-11-30T08:00:00Z",
    sha256SumsText: [
      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  ldq-remote-v0.2.0-windows-amd64-setup.exe",
      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb  ldq-remote-v0.2.0-android-arm64.apk",
      "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc  ldq-remote-relay-v0.2.0-linux-amd64",
    ].join("\n"),
  });

  // Subsequent Android-only hotfix preserves Windows & Relay untouched.
  const afterAndroid = mergeUpdateManifest({
    existingManifest: baseline,
    repo: REPO,
    tag: "android-v0.2.1",
    component: "android",
    semver: "0.2.1",
    publishedAt: "2026-12-01T08:00:00Z",
    notes: "Android hotfix",
    sha256SumsText: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd  ldq-remote-v0.2.1-android-arm64.apk",
  });
  assert.equal(afterAndroid.android.arm64.version, "0.2.1");
  assert.equal(afterAndroid.android.arm64.tag, "android-v0.2.1");
  assert.equal(afterAndroid.android.arm64.versionCode, 201);
  assert.equal(afterAndroid.windows.amd64.version, "0.2.0");
  assert.equal(afterAndroid.relay.version, "0.2.0");

  // Subsequent Windows-only hotfix preserves Android 0.2.1 and Relay 0.2.0.
  const afterWindows = mergeUpdateManifest({
    existingManifest: afterAndroid,
    repo: REPO,
    tag: "windows-v0.2.3",
    component: "windows",
    semver: "0.2.3",
    publishedAt: "2026-12-02T08:00:00Z",
    notes: "Windows hotfix",
    sha256SumsText: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee  ldq-remote-v0.2.3-windows-amd64-setup.exe",
  });
  assert.equal(afterWindows.windows.amd64.version, "0.2.3");
  assert.equal(afterWindows.windows.amd64.tag, "windows-v0.2.3");
  assert.equal(afterWindows.android.arm64.version, "0.2.1");
  assert.equal(afterWindows.relay.version, "0.2.0");

  // Subsequent Darwin-only release updates macOS targets without disturbing Windows/Android/Relay.
  const afterDarwin = mergeUpdateManifest({
    existingManifest: afterWindows,
    repo: REPO,
    tag: "darwin-v0.2.4",
    component: "darwin",
    semver: "0.2.4",
    publishedAt: "2026-12-03T08:00:00Z",
    notes: "macOS release",
    sha256SumsText: [
      "f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1  ldq-remote-darwin-v0.2.4-darwin-arm64.dmg",
      "f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2  ldq-remote-darwin-v0.2.4-darwin-arm64-portable.zip",
      "f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3  ldq-remote-darwin-v0.2.4-darwin-amd64.dmg",
      "f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4  ldq-remote-darwin-v0.2.4-darwin-arm64.pkg",
    ].join("\n"),
    assetSizes: {
      "ldq-remote-darwin-v0.2.4-darwin-arm64.dmg": 23456789,
    },
  });
  assert.equal(afterDarwin.darwin.arm64.version, "0.2.4");
  assert.equal(afterDarwin.darwin.arm64.tag, "darwin-v0.2.4");
  assert.equal(afterDarwin.darwin.arm64.setup.name, "ldq-remote-darwin-v0.2.4-darwin-arm64.pkg");
  assert.equal(afterDarwin.darwin.arm64.dmg.name, "ldq-remote-darwin-v0.2.4-darwin-arm64.dmg");
  assert.equal(afterDarwin.darwin.arm64.dmg.size, 23456789);
  assert.equal(afterDarwin.darwin.arm64.portable.name, "ldq-remote-darwin-v0.2.4-darwin-arm64-portable.zip");
  assert.equal(afterDarwin.darwin.amd64.dmg.name, "ldq-remote-darwin-v0.2.4-darwin-amd64.dmg");
  assert.equal(afterDarwin.windows.amd64.version, "0.2.3");
  assert.equal(afterDarwin.android.arm64.version, "0.2.1");
  assert.equal(afterDarwin.relay.version, "0.2.0");

  // Subsequent Linux desktop release updates linux targets without disturbing other platforms.
  const afterLinux = mergeUpdateManifest({
    existingManifest: afterDarwin,
    repo: REPO,
    tag: "linux-v0.1.2",
    component: "linux",
    semver: "0.1.2",
    publishedAt: "2026-12-24T12:00:00Z",
    notes: "Linux desktop release",
    sha256SumsText: [
      "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1  ldq-remote-v0.1.2-linux-amd64-portable.tar.gz",
      "a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2  ldq-remote-v0.1.2-linux-amd64.deb",
      "a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3  ldq-remote-v0.1.2-linux-amd64.rpm",
      "a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4  ldq-remote-headless-v0.1.2-linux-amd64.tar.gz",
      "a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5  ldq-remote-headless-v0.1.2-linux-arm64.tar.gz",
      "a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6  ldq-remote-headless-v0.1.2-linux-armv7.tar.gz",
    ].join("\n"),
    assetSizes: {
      "ldq-remote-v0.1.2-linux-amd64-portable.tar.gz": 18234567,
      "ldq-remote-v0.1.2-linux-amd64.rpm": 29123456,
      "ldq-remote-headless-v0.1.2-linux-amd64.tar.gz": 8123456,
      "ldq-remote-headless-v0.1.2-linux-arm64.tar.gz": 7823456,
      "ldq-remote-headless-v0.1.2-linux-armv7.tar.gz": 7423456,
    },
  });
  assert.equal(afterLinux.linux.amd64.version, "0.1.2");
  assert.equal(afterLinux.linux.amd64.tag, "linux-v0.1.2");
  assert.equal(afterLinux.linux.amd64.portable.name, "ldq-remote-v0.1.2-linux-amd64-portable.tar.gz");
  assert.equal(afterLinux.linux.amd64.portable.size, 18234567);
  assert.equal(afterLinux.linux.amd64.setup.name, "ldq-remote-v0.1.2-linux-amd64.deb");
  assert.equal(afterLinux.linux.amd64.rpm.name, "ldq-remote-v0.1.2-linux-amd64.rpm");
  assert.equal(afterLinux.linux.amd64.rpm.size, 29123456);
  assert.equal(afterLinux.linuxHeadless.amd64.version, "0.1.2");
  assert.equal(afterLinux.linuxHeadless.amd64.archive.name, "ldq-remote-headless-v0.1.2-linux-amd64.tar.gz");
  assert.equal(afterLinux.linuxHeadless.amd64.archive.size, 8123456);
  assert.equal(afterLinux.linuxHeadless.arm64.archive.name, "ldq-remote-headless-v0.1.2-linux-arm64.tar.gz");
  assert.equal(afterLinux.linuxHeadless.arm64.archive.size, 7823456);
  assert.equal(afterLinux.linuxHeadless.armv7.archive.name, "ldq-remote-headless-v0.1.2-linux-armv7.tar.gz");
  assert.equal(afterLinux.linuxHeadless.armv7.archive.size, 7423456);
  assert.equal(afterLinux.darwin.arm64.version, "0.2.4");
  assert.equal(afterLinux.windows.amd64.version, "0.2.3");
  assert.equal(afterLinux.android.arm64.version, "0.2.1");
  assert.equal(afterLinux.relay.version, "0.2.0");
});
