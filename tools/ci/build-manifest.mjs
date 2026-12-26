import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

export function computeAndroidVersionCode(semver) {
  const core = String(semver || "")
    .trim()
    .replace(/^v/i, "")
    .split("+")[0]
    .split("-")[0];
  const parts = core.split(".");
  const major = Number.parseInt(parts[0] || "0", 10) || 0;
  const minor = Number.parseInt(parts[1] || "1", 10) || 0;
  const patch = Number.parseInt(parts[2] || "0", 10) || 0;
  return Math.max(1, major * 10000 + minor * 100 + patch);
}

export function parseSha256Sums(content) {
  const map = new Map();
  for (const rawLine of String(content || "").split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    const m = /^([a-fA-F0-9]{64})\s+\*?(.+)$/.exec(line);
    if (!m) continue;
    const sha = m[1].toLowerCase();
    const name = path.basename(m[2].trim());
    map.set(name, sha);
  }
  return map;
}

export function normalizeDownloadUrl(repo, tag, fileName) {
  return `https://github.com/${repo}/releases/download/${encodeURIComponent(tag)}/${encodeURIComponent(fileName)}`;
}

function buildAssetEntry({ fileName, repo, tag, shaMap, sizeMap }) {
  if (!fileName) return null;
  return {
    name: fileName,
    url: normalizeDownloadUrl(repo, tag, fileName),
    sha256: shaMap.get(fileName) || "",
    size: sizeMap.get(fileName) || 0,
  };
}

export function mergeUpdateManifest({
  existingManifest = null,
  repo,
  tag,
  component = "all",
  semver = "",
  publishedAt = new Date().toISOString(),
  notes = "",
  sha256SumsText = "",
  assetSizes = {},
}) {
  const prev = existingManifest && typeof existingManifest === "object" ? existingManifest : {};
  const shaMap = parseSha256Sums(sha256SumsText);
  const sizeMap = new Map(
    Object.entries(assetSizes).map(([name, size]) => [path.basename(name), Number(size) || 0])
  );
  const allFileNames = new Set([...shaMap.keys(), ...sizeMap.keys()]);

  const next = {
    schemaVersion: 1,
    updatedAt: publishedAt,
    repository: repo,
    windows: prev.windows && typeof prev.windows === "object" ? structuredClone(prev.windows) : {},
    darwin: prev.darwin && typeof prev.darwin === "object" ? structuredClone(prev.darwin) : {},
    linux: prev.linux && typeof prev.linux === "object" ? structuredClone(prev.linux) : {},
    linuxHeadless: prev.linuxHeadless && typeof prev.linuxHeadless === "object" ? structuredClone(prev.linuxHeadless) : {},
    android: prev.android && typeof prev.android === "object" ? structuredClone(prev.android) : {},
    relay: prev.relay && typeof prev.relay === "object" ? structuredClone(prev.relay) : null,
  };

  const cleanVer = String(semver || tag || "")
    .trim()
    .replace(/^(windows|darwin|linux|android|relay)-v?/i, "")
    .replace(/^v/i, "");

  const includesWindows = component === "all" || component === "windows";
  const includesDarwin = component === "all" || component === "darwin";
  const includesLinux = component === "all" || component === "linux";
  const includesAndroid = component === "all" || component === "android";
  const includesRelay = component === "all" || component === "relay";

  if (includesWindows) {
    for (const arch of ["amd64", "arm64"]) {
      const setupFile = [...allFileNames].find((n) =>
        new RegExp(`-windows-${arch}-setup\\.exe$`, "i").test(n)
      );
      const portableFile = [...allFileNames].find((n) =>
        new RegExp(`-windows-${arch}-portable\\.zip$`, "i").test(n)
      );
      if (setupFile || portableFile) {
        const entry = {
          version: cleanVer,
          tag,
          publishedAt,
          notes,
        };
        if (setupFile) {
          entry.setup = buildAssetEntry({ fileName: setupFile, repo, tag, shaMap, sizeMap });
        }
        if (portableFile) {
          entry.portable = buildAssetEntry({ fileName: portableFile, repo, tag, shaMap, sizeMap });
        }
        next.windows[arch] = entry;
      }
    }
  }

  if (includesDarwin) {
    for (const arch of ["amd64", "arm64"]) {
      const dmgFile = [...allFileNames].find((n) =>
        new RegExp(`-darwin-${arch}\\.dmg$`, "i").test(n)
      );
      const pkgFile = [...allFileNames].find((n) =>
        new RegExp(`-darwin-${arch}\\.pkg$`, "i").test(n)
      );
      const portableZipFile = [...allFileNames].find((n) =>
        new RegExp(`-darwin-${arch}-portable\\.zip$`, "i").test(n)
      );
      const fallbackZipFile = [...allFileNames].find((n) =>
        new RegExp(`-darwin-${arch}\\.zip$`, "i").test(n)
      );
      const portableFile = portableZipFile || fallbackZipFile;
      if (dmgFile || pkgFile || portableFile) {
        const entry = {
          version: cleanVer,
          tag,
          publishedAt,
          notes,
        };
        if (pkgFile) {
          entry.setup = buildAssetEntry({ fileName: pkgFile, repo, tag, shaMap, sizeMap });
        }
        if (dmgFile) {
          entry.dmg = buildAssetEntry({ fileName: dmgFile, repo, tag, shaMap, sizeMap });
        }
        if (portableFile) {
          entry.portable = buildAssetEntry({ fileName: portableFile, repo, tag, shaMap, sizeMap });
        }
        next.darwin[arch] = entry;
      }
    }
  }

  if (includesLinux) {
    for (const arch of ["amd64", "arm64"]) {
      const debFile = [...allFileNames].find((n) =>
        new RegExp(`-linux-${arch}\\.deb$`, "i").test(n) && !/-headless-/i.test(n)
      );
      const rpmFile = [...allFileNames].find((n) =>
        new RegExp(`-linux-${arch}\\.rpm$`, "i").test(n) && !/-headless-/i.test(n)
      );
      const tarFile = [...allFileNames].find((n) =>
        new RegExp(`-linux-${arch}-portable\\.tar\\.gz$`, "i").test(n) && !/-headless-/i.test(n)
      );
      const zipFile = [...allFileNames].find((n) =>
        new RegExp(`-linux-${arch}-portable\\.zip$`, "i").test(n) && !/-headless-/i.test(n)
      );
      const portableFile = tarFile || zipFile;
      if (debFile || rpmFile || portableFile) {
        const entry = {
          version: cleanVer,
          tag,
          publishedAt,
          notes,
        };
        if (debFile) {
          entry.setup = buildAssetEntry({ fileName: debFile, repo, tag, shaMap, sizeMap });
        }
        if (rpmFile) {
          entry.rpm = buildAssetEntry({ fileName: rpmFile, repo, tag, shaMap, sizeMap });
        }
        if (portableFile) {
          entry.portable = buildAssetEntry({ fileName: portableFile, repo, tag, shaMap, sizeMap });
        }
        next.linux[arch] = entry;
      }
    }

    for (const arch of ["amd64", "arm64", "armv7"]) {
      const headlessTar = [...allFileNames].find((n) =>
        new RegExp(`^ldq-remote-headless-.+-linux-${arch}\\.tar\\.gz$`, "i").test(n)
      );
      if (headlessTar) {
        next.linuxHeadless[arch] = {
          version: cleanVer,
          tag,
          publishedAt,
          notes,
          archive: buildAssetEntry({ fileName: headlessTar, repo, tag, shaMap, sizeMap }),
        };
      }
    }
  }

  if (includesAndroid) {
    const signedApk = [...allFileNames].find((n) => /-android-arm64\.apk$/i.test(n));
    const fallbackApk = [...allFileNames].find((n) => /-android-arm64-debug\.apk$/i.test(n));
    const apkFile = signedApk || fallbackApk;
    if (apkFile) {
      next.android.arm64 = {
        version: cleanVer,
        versionCode: computeAndroidVersionCode(cleanVer),
        tag,
        publishedAt,
        notes,
        apk: buildAssetEntry({ fileName: apkFile, repo, tag, shaMap, sizeMap }),
      };
    }
  }

  if (includesRelay) {
    const amd64Bin = [...allFileNames].find((n) => /-linux-amd64$/i.test(n));
    const arm64Bin = [...allFileNames].find((n) => /-linux-arm64$/i.test(n));
    if (amd64Bin || arm64Bin) {
      const relayEntry = {
        version: cleanVer,
        tag,
        publishedAt,
        notes,
      };
      if (amd64Bin) {
        relayEntry.linuxAmd64 = buildAssetEntry({ fileName: amd64Bin, repo, tag, shaMap, sizeMap });
      }
      if (arm64Bin) {
        relayEntry.linuxArm64 = buildAssetEntry({ fileName: arm64Bin, repo, tag, shaMap, sizeMap });
      }
      next.relay = relayEntry;
    }
  }

  return next;
}

function parseCliArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 1) {
    const key = argv[i];
    if (!key.startsWith("--")) continue;
    const name = key.slice(2);
    const val = i + 1 < argv.length && !argv[i + 1].startsWith("--") ? argv[++i] : "true";
    out[name] = val;
  }
  return out;
}

function main() {
  const args = parseCliArgs(process.argv.slice(2));
  const repo = args.repo || "LDQONJ/ldq-remote";
  const tag = args.tag || "";
  const component = args.component || "all";
  const semver = args.semver || "";
  const assetsDir = args["assets-dir"] || "release-assets";
  const sumsPath = args.sums || path.join(assetsDir, "SHA256SUMS.txt");
  const existingPath = args.existing || "";
  const outPath = args.out || path.join(assetsDir, "update-manifest.json");
  const notesFile = args["notes-file"] || "";

  let existingManifest = null;
  if (existingPath && fs.existsSync(existingPath)) {
    try {
      existingManifest = JSON.parse(fs.readFileSync(existingPath, "utf8"));
    } catch {
      existingManifest = null;
    }
  }

  const sha256SumsText = fs.existsSync(sumsPath) ? fs.readFileSync(sumsPath, "utf8") : "";
  const assetSizes = {};
  if (fs.existsSync(assetsDir)) {
    for (const ent of fs.readdirSync(assetsDir, { withFileTypes: true })) {
      if (ent.isFile() && ent.name !== "SHA256SUMS.txt" && !ent.name.endsWith(".json")) {
        assetSizes[ent.name] = fs.statSync(path.join(assetsDir, ent.name)).size;
      }
    }
  }
  const notes = notesFile && fs.existsSync(notesFile) ? fs.readFileSync(notesFile, "utf8").trim() : (args.notes || "");

  const merged = mergeUpdateManifest({
    existingManifest,
    repo,
    tag,
    component,
    semver,
    publishedAt: args["published-at"] || new Date().toISOString(),
    notes,
    sha256SumsText,
    assetSizes,
  });

  fs.mkdirSync(path.dirname(path.resolve(outPath)), { recursive: true });
  fs.writeFileSync(outPath, `${JSON.stringify(merged, null, 2)}\n`, "utf8");
  console.log(`Generated manifest -> ${outPath} (component=${component}, tag=${tag}, version=${semver})`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  main();
}
