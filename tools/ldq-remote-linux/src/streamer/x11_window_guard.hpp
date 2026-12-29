#pragma once

#include <algorithm>
#include <cctype>
#include <string>

namespace ldq::linux_streamer {

struct WindowRect {
  int x = 0;
  int y = 0;
  int w = 0;
  int h = 0;

  bool valid() const { return w > 0 && h > 0; }
  int right() const { return x + w; }
  int bottom() const { return y + h; }
  int center_x() const { return x + w / 2; }
  int center_y() const { return y + h / 2; }

  bool contains_point(int px, int py) const {
    return valid() && px >= x && px < right() && py >= y && py < bottom();
  }

  WindowRect intersect(const WindowRect& other) const {
    if (!valid() || !other.valid()) return {};
    const int ix = std::max(x, other.x);
    const int iy = std::max(y, other.y);
    const int ir = std::min(right(), other.right());
    const int ib = std::min(bottom(), other.bottom());
    if (ir <= ix || ib <= iy) return {};
    return {ix, iy, ir - ix, ib - iy};
  }
};

struct FrameExtents {
  int left = 0;
  int right = 0;
  int top = 0;
  int bottom = 0;

  bool any() const { return left > 0 || right > 0 || top > 0 || bottom > 0; }
};

struct EvacuatedMovePlan {
  int move_x = 0;
  int move_y = 0;
  int resize_w = 0;
  int resize_h = 0;
  bool needs_resize = false;
};

inline bool is_privacy_curtain_wm_class(const std::string& res_name, const std::string& res_class) {
  auto lower = [](std::string s) {
    std::transform(s.begin(), s.end(), s.begin(), [](unsigned char c) {
      return static_cast<char>(std::tolower(c));
    });
    return s;
  };
  const std::string ln = lower(res_name);
  const std::string lc = lower(res_class);
  return ln == "ldq-privacy-curtain" || lc == "ldq-privacy-curtain" ||
         ln == "ldq-privacy-overlay" || lc == "ldq-privacy-overlay";
}

// Converts an X11 client window geometry into its visible bounding box by removing
// invisible GTK/CSD drop-shadow margins (_GTK_FRAME_EXTENTS) when present.
inline WindowRect compute_visible_window_rect(
    const WindowRect& raw_client_rect,
    const FrameExtents& gtk_ext) {
  const int vx = raw_client_rect.x + std::max(0, gtk_ext.left);
  const int vy = raw_client_rect.y + std::max(0, gtk_ext.top);
  const int vw = std::max(1, raw_client_rect.w - std::max(0, gtk_ext.left) - std::max(0, gtk_ext.right));
  const int vh = std::max(1, raw_client_rect.h - std::max(0, gtk_ext.top) - std::max(0, gtk_ext.bottom));
  return {vx, vy, vw, vh};
}

// Returns true when a user window's visible center sits outside the active virtual display
// (for example, stranded on a physical monitor behind the privacy screensaver curtain).
inline bool window_needs_evacuation(const WindowRect& vis_rect, const WindowRect& virtual_rect) {
  if (!vis_rect.valid() || !virtual_rect.valid()) return false;
  return !virtual_rect.contains_point(vis_rect.center_x(), vis_rect.center_y());
}

// Intersects the virtual display bounds with EWMH _NET_WORKAREA (if reasonable) so evacuated
// windows do not land under the top panel or dock.
inline WindowRect compute_virtual_work_area(
    const WindowRect& virtual_rect,
    const WindowRect& root_workarea,
    bool has_root_workarea) {
  if (!virtual_rect.valid()) return {};
  if (!has_root_workarea || !root_workarea.valid()) return virtual_rect;
  const WindowRect inter = virtual_rect.intersect(root_workarea);
  if (inter.w >= std::min(320, virtual_rect.w) && inter.h >= std::min(240, virtual_rect.h)) {
    return inter;
  }
  return virtual_rect;
}

// Computes target EWMH _NET_MOVERESIZE_WINDOW coordinates (NorthWestGravity) to relocate
// an off-virtual window cleanly inside `work_area` on the virtual display.
inline EvacuatedMovePlan compute_evacuated_window_rect(
    const WindowRect& raw_client_rect,
    const FrameExtents& gtk_ext,
    const FrameExtents& net_ext,
    const WindowRect& virtual_rect,
    const WindowRect& work_area_in,
    const WindowRect* source_mon,
    bool was_maximized_or_fs) {
  EvacuatedMovePlan plan{};
  const WindowRect work = work_area_in.valid() ? work_area_in : virtual_rect;
  if (!work.valid()) return plan;

  const FrameExtents gext{
      std::max(0, gtk_ext.left),
      std::max(0, gtk_ext.right),
      std::max(0, gtk_ext.top),
      std::max(0, gtk_ext.bottom),
  };
  const FrameExtents next{
      std::max(0, net_ext.left),
      std::max(0, net_ext.right),
      std::max(0, net_ext.top),
      std::max(0, net_ext.bottom),
  };

  if (gext.any() && !next.any()) {
    // CSD window (e.g. GTK3/GTK4 Nautilus): X11 geometry includes invisible shadow margins.
    const WindowRect vis = compute_visible_window_rect(raw_client_rect, gext);
    int new_vis_w = vis.w;
    int new_vis_h = vis.h;
    if (new_vis_w > work.w || new_vis_h > work.h) {
      new_vis_w = std::min(new_vis_w, work.w);
      new_vis_h = std::min(new_vis_h, work.h);
      plan.needs_resize = true;
    }
    plan.resize_w = new_vis_w + gext.left + gext.right;
    plan.resize_h = new_vis_h + gext.top + gext.bottom;

    const int max_x = work.x + std::max(0, work.w - new_vis_w);
    const int max_y = work.y + std::max(0, work.h - new_vis_h);
    int tvx = work.x;
    int tvy = work.y;
    if (was_maximized_or_fs) {
      tvx = work.x + std::min(64, std::max(0, (work.w - new_vis_w) / 2));
      tvy = work.y + std::min(48, std::max(0, (work.h - new_vis_h) / 2));
    } else if (source_mon && source_mon->valid()) {
      tvx = std::clamp(work.x + (vis.x - source_mon->x), work.x, max_x);
      tvy = std::clamp(work.y + (vis.y - source_mon->y), work.y, max_y);
    } else {
      tvx = std::clamp(vis.x, work.x, max_x);
      tvy = std::clamp(vis.y, work.y, max_y);
    }
    plan.move_x = tvx - gext.left;
    plan.move_y = tvy - gext.top;
    return plan;
  }

  // SSD or borderless window: _NET_MOVERESIZE_WINDOW with NorthWestGravity places outer frame
  // top-left at (move_x, move_y) and sets client size to (resize_w, resize_h).
  const int frame_x = raw_client_rect.x - next.left;
  const int frame_y = raw_client_rect.y - next.top;
  const int max_cw = std::max(160, work.w - next.left - next.right);
  const int max_ch = std::max(120, work.h - next.top - next.bottom);

  int new_cw = std::max(1, raw_client_rect.w);
  int new_ch = std::max(1, raw_client_rect.h);
  if (new_cw > max_cw || new_ch > max_ch) {
    new_cw = std::min(new_cw, max_cw);
    new_ch = std::min(new_ch, max_ch);
    plan.needs_resize = true;
  }
  plan.resize_w = new_cw;
  plan.resize_h = new_ch;

  const int outer_w = new_cw + next.left + next.right;
  const int outer_h = new_ch + next.top + next.bottom;
  const int max_x = work.x + std::max(0, work.w - outer_w);
  const int max_y = work.y + std::max(0, work.h - outer_h);
  int tfx = work.x;
  int tfy = work.y;
  if (was_maximized_or_fs) {
    tfx = work.x + std::min(64, std::max(0, (work.w - outer_w) / 2));
    tfy = work.y + std::min(48, std::max(0, (work.h - outer_h) / 2));
  } else if (source_mon && source_mon->valid()) {
    tfx = std::clamp(work.x + (frame_x - source_mon->x), work.x, max_x);
    tfy = std::clamp(work.y + (frame_y - source_mon->y), work.y, max_y);
  } else {
    tfx = std::clamp(frame_x, work.x, max_x);
    tfy = std::clamp(frame_y, work.y, max_y);
  }
  plan.move_x = tfx;
  plan.move_y = tfy;
  return plan;
}

}  // namespace ldq::linux_streamer
