#pragma once

#include "../../../ldq-remote-viewer/svg_icons_data.hpp"

#include <cairo.h>

#include <cmath>
#include <cstdlib>

namespace ldq_viewer::svg_cairo {

namespace detail {

inline void skipSep(const char*& p) {
  while (*p == ' ' || *p == '\t' || *p == '\r' || *p == '\n' || *p == ',') ++p;
}

inline bool readNumber(const char*& p, double& out) {
  skipSep(p);
  if (!*p) return false;
  char* end = nullptr;
  double v = std::strtod(p, &end);
  if (end == p) return false;
  p = end;
  out = v;
  return true;
}

inline bool readFlag(const char*& p, int& out) {
  skipSep(p);
  if (*p == '0' || *p == '1') {
    out = (*p - '0');
    ++p;
    return true;
  }
  return false;
}

inline double vecAngle(double ux, double uy, double vx, double vy) {
  double dot = ux * vx + uy * vy;
  double len = std::sqrt((ux * ux + uy * uy) * (vx * vx + vy * vy));
  if (len <= 1e-12) return 0.0;
  double cosA = std::max(-1.0, std::min(1.0, dot / len));
  double ang = std::acos(cosA);
  if (ux * vy - uy * vx < 0.0) ang = -ang;
  return ang;
}

// Convert SVG elliptical arc endpoint parameterization to Cairo arc segment.
inline void emitSvgArc(
    cairo_t* cr,
    double x1,
    double y1,
    double rx,
    double ry,
    double phiDeg,
    int largeArc,
    int sweep,
    double x2,
    double y2) {
  if (std::fabs(x1 - x2) < 1e-6 && std::fabs(y1 - y2) < 1e-6) return;
  rx = std::fabs(rx);
  ry = std::fabs(ry);
  if (rx < 1e-6 || ry < 1e-6) {
    cairo_line_to(cr, x2, y2);
    return;
  }
  constexpr double kPi = 3.14159265358979323846;
  const double phi = phiDeg * (kPi / 180.0);
  const double cosPhi = std::cos(phi);
  const double sinPhi = std::sin(phi);

  const double dx2 = (x1 - x2) * 0.5;
  const double dy2 = (y1 - y2) * 0.5;
  const double x1p = cosPhi * dx2 + sinPhi * dy2;
  const double y1p = -sinPhi * dx2 + cosPhi * dy2;

  double rx2 = rx * rx;
  double ry2 = ry * ry;
  const double x1p2 = x1p * x1p;
  const double y1p2 = y1p * y1p;
  const double lambda = x1p2 / rx2 + y1p2 / ry2;
  if (lambda > 1.0) {
    const double s = std::sqrt(lambda);
    rx *= s;
    ry *= s;
    rx2 = rx * rx;
    ry2 = ry * ry;
  }

  double num = std::max(0.0, rx2 * ry2 - rx2 * y1p2 - ry2 * x1p2);
  double den = rx2 * y1p2 + ry2 * x1p2;
  double coef = (den > 1e-12) ? std::sqrt(num / den) : 0.0;
  if (largeArc == sweep) coef = -coef;

  const double cxp = coef * (rx * y1p / ry);
  const double cyp = coef * (-ry * x1p / rx);
  const double cx = cosPhi * cxp - sinPhi * cyp + (x1 + x2) * 0.5;
  const double cy = sinPhi * cxp + cosPhi * cyp + (y1 + y2) * 0.5;

  const double ux = (x1p - cxp) / rx;
  const double uy = (y1p - cyp) / ry;
  const double vx = (-x1p - cxp) / rx;
  const double vy = (-y1p - cyp) / ry;

  const double theta1 = vecAngle(1.0, 0.0, ux, uy);
  double dtheta = vecAngle(ux, uy, vx, vy);
  if (!sweep && dtheta > 0.0) dtheta -= 2.0 * kPi;
  else if (sweep && dtheta < 0.0) dtheta += 2.0 * kPi;

  cairo_save(cr);
  cairo_translate(cr, cx, cy);
  cairo_rotate(cr, phi);
  cairo_scale(cr, rx, ry);
  if (dtheta >= 0.0) {
    cairo_arc(cr, 0.0, 0.0, 1.0, theta1, theta1 + dtheta);
  } else {
    cairo_arc_negative(cr, 0.0, 0.0, 1.0, theta1, theta1 + dtheta);
  }
  cairo_restore(cr);
}

inline void appendPathString(cairo_t* cr, const char* d, double ox, double oy, double scale) {
  if (!d) return;
  const char* p = d;
  char cmd = 0;
  double cx = 0.0, cy = 0.0;
  double sx = 0.0, sy = 0.0;

  auto tx = [&](double x) { return ox + x * scale; };
  auto ty = [&](double y) { return oy + y * scale; };

  while (*p) {
    skipSep(p);
    if (!*p) break;
    if ((*p >= 'A' && *p <= 'Z') || (*p >= 'a' && *p <= 'z')) {
      cmd = *p++;
    } else if (cmd == 0) {
      break;
    }

    switch (cmd) {
      case 'M':
      case 'm': {
        double x = 0, y = 0;
        if (!readNumber(p, x) || !readNumber(p, y)) return;
        if (cmd == 'm') { x += cx; y += cy; }
        cx = sx = x;
        cy = sy = y;
        cairo_move_to(cr, tx(cx), ty(cy));
        cmd = (cmd == 'M') ? 'L' : 'l';
        break;
      }
      case 'L':
      case 'l': {
        double x = 0, y = 0;
        if (!readNumber(p, x) || !readNumber(p, y)) return;
        if (cmd == 'l') { x += cx; y += cy; }
        cx = x;
        cy = y;
        cairo_line_to(cr, tx(cx), ty(cy));
        break;
      }
      case 'H':
      case 'h': {
        double x = 0;
        if (!readNumber(p, x)) return;
        if (cmd == 'h') x += cx;
        cx = x;
        cairo_line_to(cr, tx(cx), ty(cy));
        break;
      }
      case 'V':
      case 'v': {
        double y = 0;
        if (!readNumber(p, y)) return;
        if (cmd == 'v') y += cy;
        cy = y;
        cairo_line_to(cr, tx(cx), ty(cy));
        break;
      }
      case 'C':
      case 'c': {
        double x1 = 0, y1 = 0, x2 = 0, y2 = 0, x = 0, y = 0;
        if (!readNumber(p, x1) || !readNumber(p, y1) ||
            !readNumber(p, x2) || !readNumber(p, y2) ||
            !readNumber(p, x) || !readNumber(p, y)) return;
        if (cmd == 'c') {
          x1 += cx; y1 += cy;
          x2 += cx; y2 += cy;
          x += cx; y += cy;
        }
        cairo_curve_to(cr, tx(x1), ty(y1), tx(x2), ty(y2), tx(x), ty(y));
        cx = x;
        cy = y;
        break;
      }
      case 'A':
      case 'a': {
        double rx = 0, ry = 0, rot = 0, x = 0, y = 0;
        int largeArc = 0, sweep = 0;
        if (!readNumber(p, rx) || !readNumber(p, ry) || !readNumber(p, rot) ||
            !readFlag(p, largeArc) || !readFlag(p, sweep) ||
            !readNumber(p, x) || !readNumber(p, y)) return;
        if (cmd == 'a') { x += cx; y += cy; }
        emitSvgArc(cr, tx(cx), ty(cy), rx * scale, ry * scale, rot, largeArc, sweep, tx(x), ty(y));
        cx = x;
        cy = y;
        break;
      }
      case 'Z':
      case 'z': {
        cairo_close_path(cr);
        cx = sx;
        cy = sy;
        cmd = 0;
        break;
      }
      default:
        return;
    }
  }
}

}  // namespace detail

inline void drawSvgIcon(
    cairo_t* cr,
    const SvgStrokeIconSpec& spec,
    double x,
    double y,
    double size,
    double r,
    double g,
    double b,
    double a = 1.0) {
  if (!cr || size <= 0.0) return;
  const double scale = size / 1024.0;
  cairo_save(cr);
  cairo_set_source_rgba(cr, r, g, b, a);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairo_set_line_width(cr, std::max(1.2, static_cast<double>(spec.strokeWidth) * scale));

  if (spec.strokePaths && spec.strokeCount > 0) {
    cairo_new_path(cr);
    for (size_t i = 0; i < spec.strokeCount; ++i) {
      detail::appendPathString(cr, spec.strokePaths[i], x, y, scale);
    }
    cairo_stroke(cr);
  }
  if (spec.fillPaths && spec.fillCount > 0) {
    cairo_new_path(cr);
    for (size_t i = 0; i < spec.fillCount; ++i) {
      detail::appendPathString(cr, spec.fillPaths[i], x, y, scale);
    }
    cairo_fill(cr);
  }
  cairo_restore(cr);
}

}  // namespace ldq_viewer::svg_cairo
