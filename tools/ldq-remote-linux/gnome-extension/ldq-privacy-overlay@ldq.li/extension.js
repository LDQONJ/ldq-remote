import Clutter from 'gi://Clutter';
import Cogl from 'gi://Cogl';
import GdkPixbuf from 'gi://GdkPixbuf';
import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
import Meta from 'gi://Meta';
import Pango from 'gi://Pango';
import PangoCairo from 'gi://PangoCairo';
import St from 'gi://St';

import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';

const BUS_NAME = 'com.ldq.RemotePrivacy';
const OBJECT_PATH = '/com/ldq/RemotePrivacy';
const DBUS_IFACE = `
<node>
  <interface name="com.ldq.RemotePrivacy">
    <method name="Show">
      <arg type="s" name="mode" direction="in"/>
      <arg type="s" name="conf_path" direction="in"/>
      <arg type="as" name="phys_connectors" direction="in"/>
      <arg type="b" name="ok" direction="out"/>
      <arg type="u" name="count" direction="out"/>
      <arg type="u" name="frame_seq" direction="out"/>
    </method>
    <method name="Hide">
      <arg type="b" name="ok" direction="out"/>
    </method>
    <method name="Reload">
      <arg type="b" name="ok" direction="out"/>
    </method>
    <method name="Ping">
      <arg type="b" name="active" direction="out"/>
      <arg type="u" name="count" direction="out"/>
      <arg type="s" name="mode" direction="out"/>
      <arg type="u" name="frame_seq" direction="out"/>
    </method>
    <method name="GetOverlayState">
      <arg type="s" name="json" direction="out"/>
    </method>
    <method name="EvacuatePhysicalWindows">
      <arg type="s" name="target_connector" direction="in"/>
      <arg type="b" name="ok" direction="out"/>
      <arg type="u" name="moved" direction="out"/>
    </method>
  </interface>
</node>
`;

const DEFAULT_CONF_PATH = GLib.build_filenamev([GLib.get_user_config_dir(), 'ldq-remote', 'privacy_active.conf']);
const PI = Math.PI;

function trimAscii(s) {
    return (s ?? '').trim();
}

function isVirtualConnector(conn) {
    if (!conn) return true;
    const upper = conn.toUpperCase();
    return upper.startsWith('META-') || upper.startsWith('VIRTUAL');
}

function parseFitMode(raw) {
    const v = trimAscii(raw).toLowerCase();
    if (v === 'cover' || v === 'fill') return 'cover';
    if (v === 'center') return 'center';
    if (v === 'stretch') return 'stretch';
    return 'contain';
}

function clamp01(v) {
    if (!Number.isFinite(v)) return 0.5;
    return Math.max(0.0, Math.min(1.0, v));
}

function readTextFile(path) {
    try {
        const [ok, bytes] = GLib.file_get_contents(path);
        if (!ok || !bytes) return null;
        return new TextDecoder('utf-8').decode(bytes);
    } catch {
        return null;
    }
}

function fileStamp(path) {
    try {
        const f = Gio.File.new_for_path(path);
        const info = f.query_info(
            `${Gio.FILE_ATTRIBUTE_STANDARD_SIZE},${Gio.FILE_ATTRIBUTE_TIME_MODIFIED},${Gio.FILE_ATTRIBUTE_TIME_MODIFIED_USEC}`,
            Gio.FileQueryInfoFlags.NONE,
            null
        );
        return `${info.get_size()}:${info.get_attribute_uint64(Gio.FILE_ATTRIBUTE_TIME_MODIFIED)}:${info.get_attribute_uint32(Gio.FILE_ATTRIBUTE_TIME_MODIFIED_USEC)}`;
    } catch {
        return '';
    }
}

function parsePrivacyConfig(confPath) {
    const cfg = {
        screensaverMode: false,
        fitMode: 'contain',
        selectedId: 'builtin-logo',
        imagePath: '',
        displays: new Map(),
    };
    const path = confPath || DEFAULT_CONF_PATH;
    const raw = readTextFile(path);
    if (raw) {
        for (const rawLine of raw.split('\n')) {
            const line = rawLine.replace(/\r$/, '');
            const eq = line.indexOf('=');
            if (eq <= 0) continue;
            const k = trimAscii(line.slice(0, eq));
            const v = trimAscii(line.slice(eq + 1));
            if (k === 'mode') {
                cfg.screensaverMode = (v.toLowerCase() === 'screensaver');
            } else if (k === 'fit') {
                cfg.fitMode = parseFitMode(v);
            } else if (k === 'selected') {
                cfg.selectedId = v || 'builtin-logo';
            } else if (k === 'image_path') {
                cfg.imagePath = v;
            } else if (k.startsWith('display_img.')) {
                const dispId = trimAscii(k.slice('display_img.'.length)).toLowerCase();
                if (!dispId) continue;
                if (!cfg.displays.has(dispId)) {
                    cfg.displays.set(dispId, {
                        fitMode: cfg.fitMode,
                        coverOffsetX: 0.5,
                        coverOffsetY: 0.5,
                        selectedId: '',
                        imagePath: '',
                    });
                }
                cfg.displays.get(dispId).imagePath = v;
            } else if (k.startsWith('display.')) {
                const rest = k.slice('display.'.length);
                const dot = rest.lastIndexOf('.');
                if (dot <= 0) {
                    // Format written by privacy_settings.go / privacy_config.hpp:
                    // display.<conn>=fit,offsetX,offsetY,selectedId
                    const dispId = trimAscii(rest).toLowerCase();
                    if (!dispId) continue;
                    const parts = [];
                    let start = 0;
                    for (let i = 0; i < 3; i++) {
                        const comma = v.indexOf(',', start);
                        if (comma < 0) break;
                        parts.push(v.slice(start, comma));
                        start = comma + 1;
                    }
                    parts.push(v.slice(start));
                    if (!cfg.displays.has(dispId)) {
                        cfg.displays.set(dispId, {
                            fitMode: cfg.fitMode,
                            coverOffsetX: 0.5,
                            coverOffsetY: 0.5,
                            selectedId: '',
                            imagePath: '',
                        });
                    }
                    const entry = cfg.displays.get(dispId);
                    if (parts.length >= 1 && trimAscii(parts[0])) entry.fitMode = parseFitMode(parts[0]);
                    if (parts.length >= 2) entry.coverOffsetX = clamp01(Number.parseFloat(parts[1]));
                    if (parts.length >= 3) entry.coverOffsetY = clamp01(Number.parseFloat(parts[2]));
                    if (parts.length >= 4) entry.selectedId = trimAscii(parts[3]);
                    continue;
                }
                const dispId = trimAscii(rest.slice(0, dot)).toLowerCase();
                const field = rest.slice(dot + 1);
                if (!cfg.displays.has(dispId)) {
                    cfg.displays.set(dispId, {
                        fitMode: cfg.fitMode,
                        coverOffsetX: 0.5,
                        coverOffsetY: 0.5,
                        selectedId: '',
                        imagePath: '',
                    });
                }
                const entry = cfg.displays.get(dispId);
                if (field === 'fit') entry.fitMode = parseFitMode(v);
                else if (field === 'selected') entry.selectedId = v;
                else if (field === 'image_path') entry.imagePath = v;
                else if (field === 'offset_x') entry.coverOffsetX = clamp01(Number.parseFloat(v));
                else if (field === 'offset_y') entry.coverOffsetY = clamp01(Number.parseFloat(v));
            }
        }
        return cfg;
    }

    // Fallback to sibling privacy_settings.json if privacy_active.conf does not exist yet.
    const jsonPath = GLib.build_filenamev([GLib.path_get_dirname(path), 'privacy_settings.json']);
    const jraw = readTextFile(jsonPath);
    if (jraw) {
        try {
            const obj = JSON.parse(jraw);
            if (typeof obj.mode === 'string') {
                cfg.screensaverMode = (obj.mode.toLowerCase() === 'screensaver');
            }
            if (typeof obj.fitMode === 'string') {
                cfg.fitMode = parseFitMode(obj.fitMode);
            }
        } catch {
            // Keep defaults.
        }
    }
    return cfg;
}

function resolveDisplayConfig(cfg, displayId) {
    const out = {
        fitMode: cfg.fitMode,
        coverOffsetX: 0.5,
        coverOffsetY: 0.5,
        selectedId: cfg.selectedId || 'builtin-logo',
        imagePath: cfg.imagePath || '',
    };
    const d = cfg.displays.get(trimAscii(displayId).toLowerCase());
    if (!d) return out;
    if (d.fitMode) out.fitMode = d.fitMode;
    out.coverOffsetX = clamp01(d.coverOffsetX);
    out.coverOffsetY = clamp01(d.coverOffsetY);
    if (d.selectedId) out.selectedId = d.selectedId;
    if (d.imagePath) out.imagePath = d.imagePath;
    if (out.selectedId === 'builtin-logo') out.imagePath = '';
    return out;
}

function computeFitRect(dstW, dstH, srcW, srcH, fitMode, offX, offY) {
    const dw = Math.max(1.0, dstW);
    const dh = Math.max(1.0, dstH);
    const sw = Math.max(1.0, srcW);
    const sh = Math.max(1.0, srcH);

    if (fitMode === 'stretch') {
        return {x: 0, y: 0, w: dw, h: dh};
    }
    if (fitMode === 'center') {
        const sc = Math.min(1.0, Math.min(dw / sw, dh / sh));
        const w = sw * sc;
        const h = sh * sc;
        return {x: (dw - w) * 0.5, y: (dh - h) * 0.5, w, h};
    }
    if (fitMode === 'cover') {
        const sc = Math.max(dw / sw, dh / sh);
        const w = sw * sc;
        const h = sh * sc;
        const ox = clamp01(offX);
        const oy = clamp01(offY);
        return {x: (dw - w) * ox, y: (dh - h) * oy, w, h};
    }
    // contain
    const sc = Math.min(dw / sw, dh / sh);
    const w = sw * sc;
    const h = sh * sc;
    return {x: (dw - w) * 0.5, y: (dh - h) * 0.5, w, h};
}

function drawBuiltinLogo(cr, dstW, dstH) {
    const dw = Math.max(1.0, dstW);
    const dh = Math.max(1.0, dstH);

    cr.setSourceRGB(0, 0, 0);
    cr.rectangle(0, 0, dw, dh);
    cr.fill();

    const baseLogo = 120.0;
    const maxLogo = Math.min(dw, dh) * 0.34;
    const logoSize = Math.max(32.0, Math.min(baseLogo, maxLogo));
    const ratio = logoSize / 120.0;
    const gap = 24.0 * ratio;
    const fontPx = 27.0 * ratio;

    const layout = PangoCairo.create_layout(cr);
    const desc = Pango.FontDescription.new();
    desc.set_family('Sans');
    desc.set_weight(Pango.Weight.NORMAL);
    desc.set_absolute_size(fontPx * Pango.SCALE);
    layout.set_font_description(desc);
    layout.set_text('LDQ远程接管中', -1);

    const [textW, textH] = layout.get_pixel_size();
    const groupH = logoSize + gap + textH;
    const topY = Math.max(0.0, (dh - groupH) * 0.48);
    const logoX = (dw - logoSize) * 0.5;
    const logoY = topY;

    cr.save();
    cr.translate(logoX, logoY);
    cr.scale(logoSize / 100.0, logoSize / 100.0);

    // White squircle matching docs/logo.svg, Windows, and macOS privacy screensaver.
    cr.newPath();
    cr.moveTo(50.0, 0.0);
    cr.curveTo(10.0, 0.0, 0.0, 10.0, 0.0, 50.0);
    cr.curveTo(0.0, 90.0, 10.0, 100.0, 50.0, 100.0);
    cr.curveTo(90.0, 100.0, 100.0, 90.0, 100.0, 50.0);
    cr.curveTo(100.0, 10.0, 90.0, 0.0, 50.0, 0.0);
    cr.closePath();
    cr.setSourceRGB(1.0, 1.0, 1.0);
    cr.fill();

    // Inner brand blue (#0078FF) monitor + "L" glyph.
    cr.translate(50.0, 50.0);
    cr.scale(1.3889, 1.3889);
    cr.translate(-54.0, -54.0);
    cr.setSourceRGB(0.0, 120.0 / 255.0, 1.0);

    const addRoundedRect = (rx, ry, rw, rh, rad) => {
        const r = Math.min(rad, Math.min(rw, rh) * 0.5);
        cr.newSubPath();
        cr.arc(rx + rw - r, ry + r, r, -PI * 0.5, 0.0);
        cr.arc(rx + rw - r, ry + rh - r, r, 0.0, PI * 0.5);
        cr.arc(rx + r, ry + rh - r, r, PI * 0.5, PI);
        cr.arc(rx + r, ry + r, r, PI, PI * 1.5);
        cr.closePath();
    };

    cr.newPath();
    cr.setFillRule(1); // CAIRO_FILL_RULE_EVEN_ODD
    addRoundedRect(29.72, 31.56, 48.56, 37.54, 5.85);
    addRoundedRect(33.94, 35.78, 40.12, 29.10, 1.90);
    cr.fill();

    cr.setFillRule(0); // CAIRO_FILL_RULE_WINDING
    cr.newPath();
    cr.moveTo(48.56, 68.96);
    cr.lineTo(48.56, 69.84);
    cr.curveTo(48.56, 71.88, 46.86, 72.90, 44.82, 72.90);
    cr.lineTo(43.87, 72.90);
    cr.arcNegative(43.87, 74.67, 1.77, -PI * 0.5, PI * 0.5);
    cr.lineTo(64.13, 76.44);
    cr.arcNegative(64.13, 74.67, 1.77, PI * 0.5, -PI * 0.5);
    cr.lineTo(63.18, 72.90);
    cr.curveTo(61.14, 72.90, 59.44, 71.88, 59.44, 69.84);
    cr.lineTo(59.44, 68.96);
    cr.closePath();
    cr.fill();

    cr.newPath();
    cr.moveTo(48.36, 43.32);
    cr.arc(50.47, 43.32, 2.11, PI, 0.0);
    cr.lineTo(52.58, 54.82);
    cr.arcNegative(52.98, 54.82, 0.40, PI, PI * 0.5);
    cr.lineTo(57.54, 55.22);
    cr.arc(57.54, 57.33, 2.11, -PI * 0.5, PI * 0.5);
    cr.lineTo(49.58, 59.44);
    cr.arc(49.58, 58.22, 1.22, PI * 0.5, PI);
    cr.closePath();
    cr.fill();
    cr.restore();

    cr.setSourceRGB(1.0, 1.0, 1.0);
    cr.moveTo((dw - textW) * 0.5, logoY + logoSize + gap);
    PangoCairo.show_layout(cr, layout);
}

export default class LdqPrivacyOverlayExtension extends Extension {
    enable() {
        this._active = false;
        this._mode = 'auto';
        this._confPath = DEFAULT_CONF_PATH;
        this._physConnectors = [];
        this._cfg = parsePrivacyConfig(this._confPath);
        this._confStamp = '';
        this._imageCache = new Map();
        this._overlays = new Map(); // connector -> {root, sig, idx, x, y, w, h, paintW, paintH, painted}
        this._frameSeq = 0;
        this._ownerBusName = null;
        this._nameWatchId = 0;
        this._deferredRebuildId = 0;

        this._monitorsChangedId = Main.layoutManager.connect('monitors-changed', () => {
            if (!this._active) return;
            // Never destroy/recreate Clutter/St actors synchronously inside monitors-changed
            // while Mutter 46 is updating monitor allocations and work areas. Coalesce bursts
            // into a single deferred rebuild after layout settles.
            if (this._deferredRebuildId) {
                GLib.source_remove(this._deferredRebuildId);
                this._deferredRebuildId = 0;
            }
            this._deferredRebuildId = GLib.timeout_add(GLib.PRIORITY_DEFAULT, 80, () => {
                this._deferredRebuildId = 0;
                if (this._active) {
                    this._rebuildOverlays();
                }
                return GLib.SOURCE_REMOVE;
            });
        });
        this._restackedId = global.display.connect('restacked', () => {
            if (this._active) {
                this._raiseOverlays();
            }
        });
        this._afterPaintId = global.stage.connect('after-paint', () => {
            if (this._active && this._overlays.size > 0) {
                this._frameSeq = (this._frameSeq + 1) >>> 0;
                for (const entry of this._overlays.values()) {
                    if (entry.contentReady && this._frameSeq > entry.createdAtSeq) {
                        entry.painted = true;
                        entry.paintW = entry.paintW || entry.w;
                        entry.paintH = entry.paintH || entry.h;
                    }
                }
            }
        });

        this._reloadTimerId = GLib.timeout_add(GLib.PRIORITY_DEFAULT, 500, () => {
            if (this._active) {
                this._reloadConfigIfChanged(false);
            }
            return GLib.SOURCE_CONTINUE;
        });

        this._dbusImpl = Gio.DBusExportedObject.wrapJSObject(DBUS_IFACE, this);
        this._dbusImpl.export(Gio.DBus.session, OBJECT_PATH);
        this._busOwnerId = Gio.bus_own_name_on_connection(
            Gio.DBus.session,
            BUS_NAME,
            Gio.BusNameOwnerFlags.REPLACE,
            null,
            null
        );
    }

    disable() {
        this._hide();
        this._clearOwnerWatch();
        this._imageCache.clear();

        if (this._deferredRebuildId) {
            GLib.source_remove(this._deferredRebuildId);
            this._deferredRebuildId = 0;
        }
        if (this._reloadTimerId) {
            GLib.source_remove(this._reloadTimerId);
            this._reloadTimerId = 0;
        }
        if (this._monitorsChangedId) {
            Main.layoutManager.disconnect(this._monitorsChangedId);
            this._monitorsChangedId = 0;
        }
        if (this._restackedId) {
            global.display.disconnect(this._restackedId);
            this._restackedId = 0;
        }
        if (this._afterPaintId) {
            global.stage.disconnect(this._afterPaintId);
            this._afterPaintId = 0;
        }
        if (this._dbusImpl) {
            this._dbusImpl.unexport();
            this._dbusImpl = null;
        }
        if (this._busOwnerId) {
            Gio.bus_unown_name(this._busOwnerId);
            this._busOwnerId = 0;
        }
    }

    _clearOwnerWatch() {
        if (this._nameWatchId) {
            Gio.bus_unwatch_name(this._nameWatchId);
            this._nameWatchId = 0;
        }
        this._ownerBusName = null;
    }

    _watchSender(sender) {
        if (!sender || sender === this._ownerBusName) return;
        this._clearOwnerWatch();
        this._ownerBusName = sender;
        this._nameWatchId = Gio.bus_watch_name_on_connection(
            Gio.DBus.session,
            sender,
            Gio.BusNameWatcherFlags.NONE,
            null,
            () => {
                // Safety net: automatically remove overlay if ldq-vdd-keeper dies or disconnects D-Bus.
                this._hide();
            }
        );
    }

    _effectiveScreensaverMode() {
        if (this._mode === 'black' || this._mode === 'off') return false;
        if (this._mode === 'screensaver') return true;
        return Boolean(this._cfg.screensaverMode);
    }

    _reloadConfigIfChanged(force) {
        const stamp = fileStamp(this._confPath);
        if (!force && stamp === this._confStamp) return;
        this._confStamp = stamp;
        this._cfg = parsePrivacyConfig(this._confPath);
        if (this._active) {
            this._rebuildOverlays(true);
        }
    }

    _loadImage(path) {
        if (!path) return null;
        const stamp = fileStamp(path);
        if (!stamp) {
            this._imageCache.delete(path);
            return null;
        }
        const cached = this._imageCache.get(path);
        if (cached && cached.stamp === stamp) {
            return cached;
        }
        try {
            const raw = GdkPixbuf.Pixbuf.new_from_file(path);
            const pb = raw.apply_embedded_orientation() ?? raw;
            const w = pb.get_width();
            const h = pb.get_height();
            const fmt = pb.get_has_alpha() ? Cogl.PixelFormat.RGBA_8888 : Cogl.PixelFormat.RGB_888;
            const img = new Clutter.Image();
            img.set_bytes(pb.read_pixel_bytes(), fmt, w, h, pb.get_rowstride());
            const entry = {stamp, img, w, h};
            this._imageCache.set(path, entry);
            return entry;
        } catch (e) {
            logError(e, `[ldq-privacy-overlay] failed loading image ${path}`);
            this._imageCache.delete(path);
            return null;
        }
    }

    _getMonitorManager() {
        return global.backend.get_monitor_manager?.() ?? Meta.MonitorManager.get();
    }

    _buildOverlayActor(conn, mon, meta) {
        const root = new Clutter.Actor({
            x: mon.x,
            y: mon.y,
            width: mon.width,
            height: mon.height,
            reactive: true,
            clip_to_allocation: true,
            background_color: new Clutter.Color({red: 0, green: 0, blue: 0, alpha: 255}),
        });

        if (this._effectiveScreensaverMode()) {
            const dcfg = resolveDisplayConfig(this._cfg, conn);
            const imgEntry = (dcfg.imagePath && dcfg.selectedId !== 'builtin-logo')
                ? this._loadImage(dcfg.imagePath)
                : null;
            if (imgEntry) {
                const r = computeFitRect(
                    mon.width, mon.height, imgEntry.w, imgEntry.h,
                    dcfg.fitMode, dcfg.coverOffsetX, dcfg.coverOffsetY
                );
                const pic = new Clutter.Actor({
                    x: Math.round(r.x),
                    y: Math.round(r.y),
                    width: Math.max(1, Math.round(r.w)),
                    height: Math.max(1, Math.round(r.h)),
                    content: imgEntry.img,
                    content_gravity: Clutter.ContentGravity.RESIZE_FILL,
                });
                root.add_child(pic);
                // Wait for at least one compositor stage after-paint before reporting painted=true.
                meta.contentReady = true;
                meta.painted = false;
                meta.paintW = mon.width;
                meta.paintH = mon.height;
            } else {
                const area = new St.DrawingArea({
                    x: 0,
                    y: 0,
                    width: mon.width,
                    height: mon.height,
                });
                meta.area = area;
                meta.repaintHandlerId = area.connect('repaint', (a) => {
                    if (meta.destroyed || !this._active) return;
                    const cr = a.get_context();
                    if (!cr) return;
                    try {
                        const [aw, ah] = a.get_surface_size();
                        if (aw <= 0 || ah <= 0) return;
                        drawBuiltinLogo(cr, aw, ah);
                        if (meta.paintW !== aw || meta.paintH !== ah || !meta.contentReady) {
                            meta.paintW = aw;
                            meta.paintH = ah;
                            meta.contentReady = true;
                            meta.createdAtSeq = this._frameSeq;
                            meta.painted = false;
                            console.log(`[ldq-privacy-overlay] repaint conn=${conn} idx=${meta.idx} mon=${meta.x},${meta.y},${meta.w}x${meta.h} surface=${aw}x${ah}`);
                        }
                    } finally {
                        cr.$dispose();
                    }
                });
                root.add_child(area);
                area.queue_repaint();
            }
        } else {
            meta.contentReady = true;
            meta.painted = false;
            meta.paintW = mon.width;
            meta.paintH = mon.height;
        }
        return root;
    }

    _destroyEntry(entry) {
        if (!entry || entry.destroyed) return;
        entry.destroyed = true;
        entry.contentReady = false;
        if (entry.area && entry.repaintHandlerId) {
            try {
                entry.area.disconnect(entry.repaintHandlerId);
            } catch {
                // Ignore if already disposed.
            }
            entry.repaintHandlerId = 0;
        }
        entry.area = null;
        if (entry.root) {
            const root = entry.root;
            entry.root = null;
            if (root.get_parent()) {
                root.get_parent().remove_child(root);
            }
            root.destroy();
        }
    }

    _raiseOverlays() {
        for (const entry of this._overlays.values()) {
            if (!entry.destroyed && entry.root && entry.root.get_parent() === Main.uiGroup) {
                Main.uiGroup.set_child_above_sibling(entry.root, null);
            }
        }
    }

    _destroyAllOverlays() {
        for (const entry of this._overlays.values()) {
            this._destroyEntry(entry);
        }
        this._overlays.clear();
    }

    _rebuildOverlays(forceRedraw = false) {
        if (!this._active) {
            this._destroyAllOverlays();
            return;
        }
        const mm = this._getMonitorManager();
        const mons = Main.layoutManager.monitors ?? [];
        const target = new Map();

        for (const conn of this._physConnectors) {
            if (isVirtualConnector(conn)) continue;
            const idx = mm.get_monitor_for_connector(conn);
            if (idx >= 0 && idx < mons.length) {
                target.set(conn, {idx, mon: mons[idx]});
            }
        }

        // Remove overlays for monitors that are no longer active.
        for (const [conn, entry] of Array.from(this._overlays.entries())) {
            if (!target.has(conn)) {
                this._destroyEntry(entry);
                this._overlays.delete(conn);
            }
        }

        // Create or update overlays in Mutter's compositor scene graph.
        for (const [conn, info] of target.entries()) {
            const {idx, mon} = info;
            const existing = this._overlays.get(conn);
            const orient = mon.height > mon.width ? 'P' : 'L';
            const monScale = global.display.get_monitor_scale?.(idx) ?? 1;
            const sig = `${this._mode}:${this._confStamp}:${idx}:${mon.x},${mon.y},${mon.width}x${mon.height}:${orient}:${monScale}`;
            if (existing && !forceRedraw && existing.sig === sig) {
                if (!existing.destroyed && existing.root && existing.root.get_parent() === Main.uiGroup) {
                    Main.uiGroup.set_child_above_sibling(existing.root, null);
                }
                continue;
            }
            if (existing) {
                this._destroyEntry(existing);
            }
            const meta = {
                idx,
                x: mon.x,
                y: mon.y,
                w: mon.width,
                h: mon.height,
                paintW: 0,
                paintH: 0,
                contentReady: false,
                createdAtSeq: this._frameSeq,
                painted: false,
                destroyed: false,
                area: null,
                repaintHandlerId: 0,
                sig,
                root: null,
            };
            const geo = global.display.get_monitor_geometry(idx);
            console.log(`[ldq-privacy-overlay] overlay conn=${conn} idx=${idx} mon=${mon.x},${mon.y},${mon.width}x${mon.height} geo=${geo.x},${geo.y},${geo.width}x${geo.height} mode=${this._mode}`);
            const root = this._buildOverlayActor(conn, mon, meta);
            meta.root = root;
            Main.uiGroup.add_child(root);
            Main.uiGroup.set_child_above_sibling(root, null);
            this._overlays.set(conn, meta);
        }
        global.stage.queue_redraw();
    }

    _hide() {
        this._active = false;
        if (this._deferredRebuildId) {
            GLib.source_remove(this._deferredRebuildId);
            this._deferredRebuildId = 0;
        }
        this._destroyAllOverlays();
        this._clearOwnerWatch();
        global.stage.queue_redraw();
    }

    ShowAsync(params, invocation) {
        try {
            const [mode, confPath, physConnectors] = params;
            this._watchSender(invocation.get_sender());
            this._mode = trimAscii(mode).toLowerCase() || 'auto';
            this._confPath = trimAscii(confPath) || DEFAULT_CONF_PATH;
            this._physConnectors = (physConnectors ?? []).filter((c) => !isVirtualConnector(c));
            this._active = true;
            this._confStamp = fileStamp(this._confPath);
            this._cfg = parsePrivacyConfig(this._confPath);
            if (this._effectiveScreensaverMode()) {
                // Pre-decode any configured custom images immediately while monitors are still off.
                if (this._cfg.imagePath && this._cfg.selectedId !== 'builtin-logo') {
                    this._loadImage(this._cfg.imagePath);
                }
                for (const d of this._cfg.displays.values()) {
                    if (d.imagePath && d.selectedId !== 'builtin-logo') {
                        this._loadImage(d.imagePath);
                    }
                }
            }
            this._rebuildOverlays(true);
            invocation.return_value(new GLib.Variant('(buu)', [true, this._overlays.size, this._frameSeq]));
        } catch (e) {
            logError(e, '[ldq-privacy-overlay] Show failed');
            invocation.return_value(new GLib.Variant('(buu)', [false, 0, this._frameSeq]));
        }
    }

    HideAsync(_params, invocation) {
        this._hide();
        invocation.return_value(new GLib.Variant('(b)', [true]));
    }

    ReloadAsync(_params, invocation) {
        if (this._active) {
            this._reloadConfigIfChanged(true);
        }
        invocation.return_value(new GLib.Variant('(b)', [true]));
    }

    PingAsync(_params, invocation) {
        invocation.return_value(new GLib.Variant('(busu)', [
            this._active,
            this._overlays.size,
            this._mode,
            this._frameSeq,
        ]));
    }

    GetOverlayStateAsync(_params, invocation) {
        const overlays = [];
        for (const [conn, e] of this._overlays.entries()) {
            overlays.push({
                conn,
                idx: e.idx,
                x: e.x,
                y: e.y,
                w: e.w,
                h: e.h,
                paintW: e.paintW,
                paintH: e.paintH,
                painted: Boolean(e.painted),
            });
        }
        const payload = JSON.stringify({
            active: this._active,
            count: this._overlays.size,
            mode: this._mode,
            frameSeq: this._frameSeq,
            overlays,
        });
        invocation.return_value(new GLib.Variant('(s)', [payload]));
    }

    EvacuatePhysicalWindowsAsync(params, invocation) {
        try {
            const [targetConnector] = params;
            const conn = trimAscii(targetConnector);
            if (!conn) {
                invocation.return_value(new GLib.Variant('(bu)', [false, 0]));
                return;
            }
            const mm = this._getMonitorManager();
            const targetIdx = mm.get_monitor_for_connector(conn);
            if (targetIdx < 0) {
                invocation.return_value(new GLib.Variant('(bu)', [false, 0]));
                return;
            }
            const windows = global.display.list_all_windows?.()
                ?? (global.get_window_actors?.() ?? []).map((a) => a?.meta_window).filter(Boolean);
            let moved = 0;
            for (const win of windows) {
                if (!win) continue;
                if (win.is_override_redirect?.() || win.minimized) continue;
                const wtype = win.window_type;
                if (wtype !== Meta.WindowType.NORMAL &&
                    wtype !== Meta.WindowType.DIALOG &&
                    wtype !== Meta.WindowType.UTILITY) {
                    continue;
                }
                const wmClass = trimAscii(win.get_wm_class?.() ?? '').toLowerCase();
                const wmInst = trimAscii(win.get_wm_class_instance?.() ?? '').toLowerCase();
                if (wmClass === 'ldq-privacy-curtain' || wmInst === 'ldq-privacy-curtain' ||
                    wmClass === 'ldq-privacy-overlay' || wmInst === 'ldq-privacy-overlay') {
                    continue;
                }
                if (win.is_skip_taskbar?.() && wtype === Meta.WindowType.NORMAL) {
                    continue;
                }
                if (win.get_monitor?.() === targetIdx) continue;
                win.move_to_monitor(targetIdx);
                moved++;
            }
            invocation.return_value(new GLib.Variant('(bu)', [true, moved]));
        } catch (e) {
            logError(e, '[ldq-privacy-overlay] EvacuatePhysicalWindows failed');
            invocation.return_value(new GLib.Variant('(bu)', [false, 0]));
        }
    }
}
