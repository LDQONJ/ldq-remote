#include "virtual_display.hpp"
#include "third_party/parsec-vdd.h"

#include <algorithm>
#include <array>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <cwctype>
#include <map>
#include <set>
#include <sstream>
#include <vector>
#include <WtsApi32.h>

#pragma comment(lib, "advapi32.lib")
#pragma comment(lib, "user32.lib")
#pragma comment(lib, "wtsapi32.lib")

namespace ldq {

namespace {

constexpr uint32_t kBackupMagic = 0x4451444C;  // 'LDQD'
constexpr uint32_t kBackupVersion = 1;

std::atomic<int64_t> g_last_topology_steady_ms{0};
std::atomic<int64_t> g_last_driver_recover_steady_ms{0};
std::atomic<int64_t> g_last_driver_pnp_reset_steady_ms{0};

int64_t steady_now_ms() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

void mark_topology_changed_now() {
  g_last_topology_steady_ms.store(steady_now_ms());
}

bool wait_global_topology_cooldown(int min_ms) {
  int64_t last = g_last_topology_steady_ms.load();
  if (last <= 0 || min_ms <= 0) return false;
  int64_t elapsed = steady_now_ms() - last;
  if (elapsed >= 0 && elapsed < min_ms) {
    std::this_thread::sleep_for(std::chrono::milliseconds(min_ms - elapsed));
    return true;
  }
  return false;
}

bool change_parsec_vdd_devnode_state(DWORD state_change) {
  HDEVINFO dev_info = ::SetupDiGetClassDevsA(&parsec_vdd::VDD_CLASS_GUID, nullptr, nullptr, DIGCF_PRESENT);
  if (dev_info == INVALID_HANDLE_VALUE) {
    return false;
  }

  bool changed = false;
  SP_DEVINFO_DATA dev_data{};
  dev_data.cbSize = sizeof(dev_data);
  for (DWORD idx = 0; ::SetupDiEnumDeviceInfo(dev_info, idx, &dev_data); ++idx) {
    DWORD req_sz = 0;
    ::SetupDiGetDeviceRegistryPropertyA(dev_info, &dev_data, SPDRP_HARDWAREID, nullptr, nullptr, 0, &req_sz);
    if (req_sz == 0) continue;
    std::vector<char> buf(req_sz + 2, '\0');
    DWORD reg_type = 0;
    if (!::SetupDiGetDeviceRegistryPropertyA(
            dev_info,
            &dev_data,
            SPDRP_HARDWAREID,
            &reg_type,
            reinterpret_cast<PBYTE>(buf.data()),
            req_sz,
            nullptr)) {
      continue;
    }
    bool match = false;
    if (reg_type == REG_SZ || reg_type == REG_MULTI_SZ) {
      for (const char* p = buf.data(); p && *p; p += std::strlen(p) + 1) {
        if (_stricmp(p, parsec_vdd::VDD_HARDWARE_ID) == 0) {
          match = true;
          break;
        }
      }
    }
    if (!match) continue;

    SP_PROPCHANGE_PARAMS pcp{};
    pcp.ClassInstallHeader.cbSize = sizeof(SP_CLASSINSTALL_HEADER);
    pcp.ClassInstallHeader.InstallFunction = DIF_PROPERTYCHANGE;
    pcp.Scope = DICS_FLAG_GLOBAL;
    pcp.HwProfile = 0;
    pcp.StateChange = state_change;
    if (::SetupDiSetClassInstallParamsA(dev_info, &dev_data, &pcp.ClassInstallHeader, sizeof(pcp))) {
      changed = (::SetupDiCallClassInstaller(DIF_PROPERTYCHANGE, dev_info, &dev_data) != FALSE);
    }
    break;
  }
  ::SetupDiDestroyDeviceInfoList(dev_info);
  return changed;
}

bool restart_parsec_vdd_devnode_cycle() {
  const bool disabled = change_parsec_vdd_devnode_state(DICS_DISABLE);
  std::this_thread::sleep_for(std::chrono::milliseconds(disabled ? 300 : 100));
  return change_parsec_vdd_devnode_state(DICS_ENABLE);
}

bool wcs_icontains(const wchar_t* hay, const wchar_t* needle) {
  if (!hay || !needle || !*needle) return false;
  size_t nlen = std::wcslen(needle);
  for (const wchar_t* p = hay; *p; ++p) {
    if (_wcsnicmp(p, needle, nlen) == 0) return true;
  }
  return false;
}

void sync_to_active_desktop() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, MAXIMUM_ALLOWED);
  }
  if (desk) {
    ::SetThreadDesktop(desk);
    ::CloseDesktop(desk);
  }
}

bool is_parsec_target(LUID adapter_id, UINT32 target_id) {
  DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
  tname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_TARGET_NAME;
  tname.header.size = sizeof(tname);
  tname.header.adapterId = adapter_id;
  tname.header.id = target_id;
  if (::DisplayConfigGetDeviceInfo(&tname.header) != ERROR_SUCCESS) {
    return false;
  }
  return wcs_icontains(tname.monitorFriendlyDeviceName, L"ParsecVDA") ||
         wcs_icontains(tname.monitorDevicePath, L"PSCCDD0") ||
         wcs_icontains(tname.monitorDevicePath, L"PARSEC");
}

bool is_mtt_vdd_text(const wchar_t* text) {
  return wcs_icontains(text, L"Virtual Display") ||
         wcs_icontains(text, L"VDD by MTT") ||
         wcs_icontains(text, L"MttVDD") ||
         wcs_icontains(text, L"MTTVDD") ||
         wcs_icontains(text, L"MTT1337");
}

bool is_gdi_device_mtt_vdd(const std::wstring& gdi_dev) {
  if (gdi_dev.empty()) return false;
  DISPLAY_DEVICEW dd{};
  dd.cb = sizeof(dd);
  for (DWORD idx = 0; ::EnumDisplayDevicesW(nullptr, idx, &dd, 0); ++idx) {
    if (_wcsicmp(dd.DeviceName, gdi_dev.c_str()) == 0) {
      if (is_mtt_vdd_text(dd.DeviceString) || is_mtt_vdd_text(dd.DeviceID)) {
        return true;
      }
      DISPLAY_DEVICEW mon{};
      mon.cb = sizeof(mon);
      for (DWORD m = 0; ::EnumDisplayDevicesW(gdi_dev.c_str(), m, &mon, 0); ++m) {
        if (is_mtt_vdd_text(mon.DeviceString) || is_mtt_vdd_text(mon.DeviceID)) {
          return true;
        }
        mon = {};
        mon.cb = sizeof(mon);
      }
      break;
    }
    dd = {};
    dd.cb = sizeof(dd);
  }
  return false;
}

bool is_mtt_or_generic_virtual_target_info(
    const DISPLAYCONFIG_TARGET_DEVICE_NAME& tname,
    bool* out_is_mtt_vdd = nullptr) {
  if (out_is_mtt_vdd) *out_is_mtt_vdd = false;
  const bool is_mtt = is_mtt_vdd_text(tname.monitorFriendlyDeviceName) ||
                      is_mtt_vdd_text(tname.monitorDevicePath);
  if (out_is_mtt_vdd && is_mtt) {
    *out_is_mtt_vdd = true;
  }
  return is_mtt ||
         wcs_icontains(tname.monitorFriendlyDeviceName, L"VirtualDisplay") ||
         wcs_icontains(tname.monitorFriendlyDeviceName, L"Indirect Display") ||
         wcs_icontains(tname.monitorFriendlyDeviceName, L"IddSample") ||
         wcs_icontains(tname.monitorFriendlyDeviceName, L"USBMMIDD") ||
         wcs_icontains(tname.monitorDevicePath, L"Idd");
}

bool is_mtt_or_generic_virtual_target(LUID adapter_id, UINT32 target_id, bool* out_is_mtt_vdd = nullptr) {
  if (out_is_mtt_vdd) *out_is_mtt_vdd = false;
  DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
  tname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_TARGET_NAME;
  tname.header.size = sizeof(tname);
  tname.header.adapterId = adapter_id;
  tname.header.id = target_id;
  if (::DisplayConfigGetDeviceInfo(&tname.header) != ERROR_SUCCESS) {
    return false;
  }
  if (is_parsec_target(adapter_id, target_id)) {
    return false;
  }
  return is_mtt_or_generic_virtual_target_info(tname, out_is_mtt_vdd);
}

bool is_non_parsec_virtual_target(
    LUID adapter_id,
    UINT32 target_id,
    const std::wstring& gdi_dev = std::wstring()) {
  if (is_mtt_or_generic_virtual_target(adapter_id, target_id, nullptr)) {
    return true;
  }
  return !gdi_dev.empty() && is_gdi_device_mtt_vdd(gdi_dev);
}

bool is_virtual_display_target(
    LUID adapter_id,
    UINT32 target_id,
    const std::wstring& gdi_dev = std::wstring()) {
  if (is_parsec_target(adapter_id, target_id)) {
    return true;
  }
  return is_non_parsec_virtual_target(adapter_id, target_id, gdi_dev);
}

bool has_parsec_target_in_paths(const std::vector<DISPLAYCONFIG_PATH_INFO>& paths) {
  for (const auto& p : paths) {
    if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      return true;
    }
  }
  return false;
}

bool should_use_canonical_vdd_id(bool is_parsec, bool is_virtual, bool has_parsec) {
  return is_parsec || (is_virtual && !has_parsec);
}

struct DisplayModeEntry {
  uint32_t width = 0;
  uint32_t height = 0;
  uint32_t hz = 0;
  uint32_t bpp = 32;
};

bool pick_best_display_mode_entry(
    const std::vector<DisplayModeEntry>& entries,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    size_t& out_index,
    bool& out_exact_res) {
  out_index = 0;
  out_exact_res = false;
  if (entries.empty()) return false;

  bool found_exact = false;
  bool found_exact_hz = false;
  int best_exact_hz_diff = 100000;
  size_t exact_idx = 0;

  bool found_fallback = false;
  double best_fallback_score = 1e18;
  size_t fallback_idx = 0;

  const double req_aspect = (req_h > 0) ? (static_cast<double>(req_w) / static_cast<double>(req_h)) : 1.6;
  const double req_area = static_cast<double>(std::max<uint32_t>(1, req_w)) * std::max<uint32_t>(1, req_h);

  for (size_t i = 0; i < entries.size(); ++i) {
    const auto& e = entries[i];
    if (e.bpp != 32 || e.width < 480 || e.height < 480 || (e.width < 640 && e.height < 640)) continue;

    const int hz_diff = std::abs(static_cast<int>(e.hz) - static_cast<int>(req_fps));
    if (e.width == req_w && e.height == req_h) {
      const bool exact_hz = (e.hz == req_fps);
      if (!found_exact ||
          (exact_hz && !found_exact_hz) ||
          (exact_hz == found_exact_hz && hz_diff < best_exact_hz_diff)) {
        found_exact = true;
        found_exact_hz = exact_hz;
        best_exact_hz_diff = hz_diff;
        exact_idx = i;
      }
      continue;
    }

    const double aspect = static_cast<double>(e.width) / static_cast<double>(e.height);
    const double aspect_diff = std::abs(aspect - req_aspect) / std::max(0.1, req_aspect);
    const double area = static_cast<double>(e.width) * static_cast<double>(e.height);
    const double rel_area_diff = std::abs(area - req_area) / std::max(1.0, req_area);
    // Prefer same aspect ratio first, then closest pixel budget (penalize ultra-small < target slightly more).
    const double undersize_penalty = (area < req_area) ? 0.12 : 0.0;
    const double score = aspect_diff * 100.0 + rel_area_diff * 10.0 + undersize_penalty + hz_diff * 0.02;
    if (!found_fallback || score < best_fallback_score) {
      found_fallback = true;
      best_fallback_score = score;
      fallback_idx = i;
    }
  }

  if (found_exact) {
    out_index = exact_idx;
    out_exact_res = true;
    return true;
  }
  if (found_fallback) {
    out_index = fallback_idx;
    out_exact_res = false;
    return true;
  }
  return false;
}

bool choose_best_display_mode_for_device(
    const wchar_t* gdi_device,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    DEVMODEW& out_dm,
    bool& out_exact_res) {
  out_exact_res = false;
  if (!gdi_device || !*gdi_device) return false;

  std::vector<DEVMODEW> raw_modes;
  std::vector<DisplayModeEntry> entries;
  DEVMODEW probe{};
  probe.dmSize = sizeof(probe);
  for (DWORD idx = 0; ::EnumDisplaySettingsW(gdi_device, idx, &probe); ++idx) {
    raw_modes.push_back(probe);
    entries.push_back(DisplayModeEntry{
        static_cast<uint32_t>(probe.dmPelsWidth),
        static_cast<uint32_t>(probe.dmPelsHeight),
        static_cast<uint32_t>(probe.dmDisplayFrequency),
        static_cast<uint32_t>(probe.dmBitsPerPel)});
    probe = {};
    probe.dmSize = sizeof(probe);
  }
  size_t chosen_idx = 0;
  if (!pick_best_display_mode_entry(entries, req_w, req_h, req_fps, chosen_idx, out_exact_res)) {
    return false;
  }
  out_dm = raw_modes[chosen_idx];
  return true;
}

bool should_replug_vdd_for_mode_change(
    bool target_present,
    bool exact_res_enumerated,
    bool driver_ready) {
  if (!target_present) return true;
  return !exact_res_enumerated && driver_ready;
}

bool is_standard_mtt_vdd_resolution(uint32_t w, uint32_t h) {
  static constexpr std::pair<uint32_t, uint32_t> kStandard[] = {
      {800, 600},
      {1280, 720},
      {1366, 768},
      {1440, 900},
      {1920, 1080},
      {1920, 1200},
      {2560, 1440},
      {3840, 2160},
  };
  for (const auto& s : kStandard) {
    if (s.first == w && s.second == h) return true;
  }
  return false;
}

bool parse_mtt_xml_uint_tag(const std::string& block, const char* tag, uint32_t& out) {
  const std::string open = std::string("<") + tag + ">";
  const std::string close = std::string("</") + tag + ">";
  const size_t p1 = block.find(open);
  if (p1 == std::string::npos) return false;
  const size_t p2 = block.find(close, p1 + open.size());
  if (p2 == std::string::npos) return false;
  const std::string num = block.substr(p1 + open.size(), p2 - (p1 + open.size()));
  if (num.empty()) return false;
  uint64_t val = 0;
  for (char ch : num) {
    if (ch < '0' || ch > '9') return false;
    val = val * 10 + static_cast<uint64_t>(ch - '0');
  }
  out = static_cast<uint32_t>(val);
  return true;
}

bool upsert_mtt_vdd_xml_resolution(
    const std::string& xml,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    std::string& out_xml,
    bool& out_modified) {
  out_modified = false;
  if (xml.empty() || req_w < 480 || req_h < 480 || (req_w < 640 && req_h < 640)) return false;
  const std::string needle_w = "<width>" + std::to_string(req_w) + "</width>";
  const std::string needle_h = "<height>" + std::to_string(req_h) + "</height>";

  size_t g_rates = 0;
  for (size_t gp = 0; (gp = xml.find("<g_refresh_rate>", gp)) != std::string::npos; gp += 16) {
    ++g_rates;
  }
  // Windows IddCxMonitorArrival rejects monitors whose target mode count exceeds ~160 (STATUS_NOT_SUPPORTED).
  // Keep total <resolution> blocks bounded so (entries * (global_rates + 1)) stays comfortably below 140.
  const size_t max_entries = std::clamp<size_t>(140 / std::max<size_t>(1, g_rates + 1), 8, 20);

  struct XmlResSpan {
    size_t start = 0;
    size_t end = 0;
    bool standard = false;
  };
  std::vector<XmlResSpan> existing;
  size_t pos = 0;
  while ((pos = xml.find("<resolution>", pos)) != std::string::npos) {
    const size_t end_pos = xml.find("</resolution>", pos);
    if (end_pos == std::string::npos) break;
    const size_t full_end = end_pos + 13;
    const std::string block = xml.substr(pos, end_pos - pos);
    if (block.find(needle_w) != std::string::npos && block.find(needle_h) != std::string::npos) {
      out_xml = xml;
      return true;
    }
    uint32_t bw = 0, bh = 0;
    const bool is_std = parse_mtt_xml_uint_tag(block, "width", bw) &&
                        parse_mtt_xml_uint_tag(block, "height", bh) &&
                        is_standard_mtt_vdd_resolution(bw, bh);
    existing.push_back(XmlResSpan{pos, full_end, is_std});
    pos = full_end;
  }

  std::string working = xml;
  if (existing.size() >= max_entries) {
    size_t need_remove = existing.size() - max_entries + 1;
    std::vector<std::pair<size_t, size_t>> remove_spans;
    for (const auto& sp : existing) {
      if (need_remove == 0) break;
      if (!sp.standard) {
        size_t s = sp.start;
        while (s > 0 && (working[s - 1] == ' ' || working[s - 1] == '\t')) --s;
        size_t e = sp.end;
        if (e < working.size() && working[e] == '\r') ++e;
        if (e < working.size() && working[e] == '\n') ++e;
        remove_spans.push_back({s, e});
        --need_remove;
      }
    }
    for (auto it = remove_spans.rbegin(); it != remove_spans.rend(); ++it) {
      working.erase(it->first, it->second - it->first);
    }
  }

  const size_t close_tag = working.find("</resolutions>");
  if (close_tag == std::string::npos) {
    return false;
  }
  const uint32_t hz = std::clamp<uint32_t>(req_fps, 30, 120);
  const std::string entry =
      "        <resolution>\r\n"
      "            <width>" + std::to_string(req_w) + "</width>\r\n"
      "            <height>" + std::to_string(req_h) + "</height>\r\n"
      "            <refresh_rate>" + std::to_string(hz) + "</refresh_rate>\r\n"
      "        </resolution>\r\n";
  out_xml = working.substr(0, close_tag) + entry + working.substr(close_tag);
  out_modified = true;
  return true;
}

// Note: On MTT Virtual Display Driver (MttVDD v23.x, especially ARM64), writing
// RELOAD_DRIVER/PING to \\.\pipe\MTTVirtualDisplayPipe crashes WUDFHost.exe and
// eventually triggers UMDF Error 43 after 5 restarts. Persist missing resolutions
// cleanly into vdd_settings.xml without touching that pipe.
bool persist_mtt_vdd_xml_resolution(uint32_t req_w, uint32_t req_h, uint32_t req_fps) {
  const wchar_t* xml_path = L"C:\\VirtualDisplayDriver\\vdd_settings.xml";
  HANDLE hf = ::CreateFileW(xml_path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) {
    return false;
  }
  LARGE_INTEGER sz{};
  if (!::GetFileSizeEx(hf, &sz) || sz.QuadPart <= 0 || sz.QuadPart > 1024 * 1024) {
    ::CloseHandle(hf);
    return false;
  }
  std::string xml(static_cast<size_t>(sz.QuadPart), '\0');
  DWORD read_bytes = 0;
  BOOL rok = ::ReadFile(hf, xml.data(), static_cast<DWORD>(xml.size()), &read_bytes, nullptr);
  ::CloseHandle(hf);
  if (!rok || read_bytes == 0) {
    return false;
  }
  xml.resize(read_bytes);

  std::string next_xml;
  bool modified = false;
  if (!upsert_mtt_vdd_xml_resolution(xml, req_w, req_h, req_fps, next_xml, modified) || !modified) {
    return false;
  }

  HANDLE wf = ::CreateFileW(xml_path, GENERIC_WRITE, FILE_SHARE_READ, nullptr, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (wf == INVALID_HANDLE_VALUE) {
    return false;
  }
  DWORD written = 0;
  BOOL wok = ::WriteFile(wf, next_xml.data(), static_cast<DWORD>(next_xml.size()), &written, nullptr);
  ::CloseHandle(wf);
  if (!wok || written != next_xml.size()) {
    return false;
  }

  std::printf("[vdd] persisted %ux%u@%uHz into vdd_settings.xml (takes effect after MTT VDD reload/reboot)\n",
              req_w, req_h, req_fps);
  std::fflush(stdout);
  return true;
}

std::wstring query_gdi_source_name(LUID adapter_id, UINT32 source_id) {
  DISPLAYCONFIG_SOURCE_DEVICE_NAME sname{};
  sname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME;
  sname.header.size = sizeof(sname);
  sname.header.adapterId = adapter_id;
  sname.header.id = source_id;
  if (::DisplayConfigGetDeviceInfo(&sname.header) == ERROR_SUCCESS) {
    return std::wstring(sname.viewGdiDeviceName);
  }
  return {};
}

bool query_display_config_paths(
    UINT32 flags,
    std::vector<DISPLAYCONFIG_PATH_INFO>& out_paths,
    std::vector<DISPLAYCONFIG_MODE_INFO>& out_modes) {
  for (int attempt = 0; attempt < 4; ++attempt) {
    UINT32 np = 0, nm = 0;
    if (::GetDisplayConfigBufferSizes(flags, &np, &nm) != ERROR_SUCCESS) {
      return false;
    }
    out_paths.resize(np);
    out_modes.resize(nm);
    LONG rc = ::QueryDisplayConfig(
        flags,
        &np,
        out_paths.empty() ? nullptr : out_paths.data(),
        &nm,
        out_modes.empty() ? nullptr : out_modes.data(),
        nullptr);
    if (rc == ERROR_SUCCESS) {
      out_paths.resize(np);
      out_modes.resize(nm);
      return true;
    }
    if (rc != ERROR_INSUFFICIENT_BUFFER) {
      return false;
    }
  }
  return false;
}

bool query_all_paths_vdd_info(
    int vdd_index,
    DISPLAYCONFIG_PATH_INFO& out_path,
    std::wstring& out_gdi_device,
    bool require_target_available) {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ALL_PATHS, paths, modes)) {
    return false;
  }

  UINT32 preferred_uid = static_cast<UINT32>(0x100 + std::max(0, vdd_index));
  bool found = false;
  bool found_exact_uid = false;
  UINT32 best_source_id = 0xFFFFFFFF;

  for (const auto& p : paths) {
    if (require_target_available && !p.targetInfo.targetAvailable) {
      continue;
    }
    if (!is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      continue;
    }
    bool exact_uid = (p.targetInfo.id == preferred_uid);
    bool is_active = (p.flags & DISPLAYCONFIG_PATH_ACTIVE) != 0;
    if (!found ||
        (exact_uid && !found_exact_uid) ||
        (exact_uid == found_exact_uid && (is_active || p.sourceInfo.id < best_source_id))) {
      out_path = p;
      out_gdi_device = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
      found = true;
      found_exact_uid = exact_uid;
      best_source_id = p.sourceInfo.id;
    }
  }
  return found;
}

struct CustomVddSlot {
  bool present = false;
  uint32_t width = 0;
  uint32_t height = 0;
  uint32_t hz = 0;
};

struct CustomVddSlotPlanResult {
  bool modified[5]{};
};

// Ensures ParsecVDA custom registry slots (0..4) contain both (req_w, req_h) and,
// for non-square dimensions within ParsecVDA limits, its rotated counterpart
// (req_h, req_w) so landscape<->portrait switches avoid driver replug stalls.
inline CustomVddSlotPlanResult plan_custom_vdd_slots(
    std::array<CustomVddSlot, 5>& slots,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps) {
  CustomVddSlotPlanResult result{};
  const uint32_t target_hz = std::max<uint32_t>(30, req_fps);
  const bool pair_valid =
      req_w != req_h &&
      req_w >= 480 && req_h >= 480 &&
      req_w <= 3840 && req_h <= 3840 &&
      static_cast<uint64_t>(req_w) * static_cast<uint64_t>(req_h) <= 3840ULL * 2400ULL;

  auto find_matching = [&](uint32_t w, uint32_t h) -> int {
    for (int i = 0; i < 5; ++i) {
      if (slots[i].present && slots[i].width == w && slots[i].height == h) {
        return i;
      }
    }
    return -1;
  };

  auto ensure_mode = [&](uint32_t w, uint32_t h, uint32_t protect_w, uint32_t protect_h) {
    const int existing = find_matching(w, h);
    if (existing >= 0) {
      if (slots[existing].hz < target_hz) {
        slots[existing].hz = target_hz;
        result.modified[existing] = true;
      }
      return;
    }
    int chosen = -1;
    // Fill empty slots from index 0 upward so ParsecVDA sees contiguous keys.
    for (int i = 0; i < 5; ++i) {
      if (!slots[i].present) {
        chosen = i;
        break;
      }
    }
    // Otherwise evict from highest slot down while sparing the paired orientation.
    if (chosen < 0) {
      for (int i = 4; i >= 0; --i) {
        const bool is_protected = (protect_w > 0 && slots[i].width == protect_w && slots[i].height == protect_h);
        if (!is_protected) {
          chosen = i;
          break;
        }
      }
    }
    if (chosen < 0) {
      chosen = 4;
    }
    slots[chosen] = CustomVddSlot{true, w, h, target_hz};
    result.modified[chosen] = true;
  };

  ensure_mode(req_w, req_h, pair_valid ? req_h : 0, pair_valid ? req_w : 0);
  if (pair_valid) {
    ensure_mode(req_h, req_w, req_w, req_h);
  }
  return result;
}

void ensure_custom_vdd_slot_for_mode(uint32_t req_w, uint32_t req_h, uint32_t req_fps) {
  HKEY base = nullptr;
  if (::RegCreateKeyExW(
          HKEY_LOCAL_MACHINE,
          L"SOFTWARE\\Parsec\\vdd",
          0,
          nullptr,
          REG_OPTION_NON_VOLATILE,
          KEY_READ | KEY_WRITE,
          nullptr,
          &base,
          nullptr) != ERROR_SUCCESS) {
    return;
  }

  std::array<CustomVddSlot, 5> slots{};
  for (int i = 0; i < 5; ++i) {
    wchar_t sub[4]{};
    std::swprintf(sub, 4, L"%d", i);
    HKEY hk = nullptr;
    if (::RegOpenKeyExW(base, sub, 0, KEY_READ, &hk) == ERROR_SUCCESS) {
      DWORD w = 0, h = 0, hz = 0, sz = sizeof(DWORD);
      bool has_w = ::RegQueryValueExW(hk, L"width", nullptr, nullptr, reinterpret_cast<BYTE*>(&w), &sz) == ERROR_SUCCESS;
      sz = sizeof(DWORD);
      bool has_h = ::RegQueryValueExW(hk, L"height", nullptr, nullptr, reinterpret_cast<BYTE*>(&h), &sz) == ERROR_SUCCESS;
      sz = sizeof(DWORD);
      bool has_hz = ::RegQueryValueExW(hk, L"hz", nullptr, nullptr, reinterpret_cast<BYTE*>(&hz), &sz) == ERROR_SUCCESS;
      ::RegCloseKey(hk);
      if (has_w && has_h && has_hz && w > 0 && h > 0) {
        slots[i] = CustomVddSlot{true, w, h, hz};
      }
    }
  }

  const CustomVddSlotPlanResult plan = plan_custom_vdd_slots(slots, req_w, req_h, req_fps);
  for (int i = 0; i < 5; ++i) {
    if (!plan.modified[i] || !slots[i].present) {
      continue;
    }
    wchar_t sub[4]{};
    std::swprintf(sub, 4, L"%d", i);
    HKEY hk = nullptr;
    if (::RegCreateKeyExW(base, sub, 0, nullptr, REG_OPTION_NON_VOLATILE, KEY_WRITE, nullptr, &hk, nullptr) == ERROR_SUCCESS) {
      DWORD dw = slots[i].width, dh = slots[i].height, dhz = slots[i].hz;
      ::RegSetValueExW(hk, L"width", 0, REG_DWORD, reinterpret_cast<const BYTE*>(&dw), sizeof(dw));
      ::RegSetValueExW(hk, L"height", 0, REG_DWORD, reinterpret_cast<const BYTE*>(&dh), sizeof(dh));
      ::RegSetValueExW(hk, L"hz", 0, REG_DWORD, reinterpret_cast<const BYTE*>(&dhz), sizeof(dhz));
      ::RegCloseKey(hk);
    }
  }
  ::RegCloseKey(base);
}

struct PhysicalTargetExpectation {
  LUID adapter_id{};
  UINT32 target_id = 0;
  DISPLAYCONFIG_VIDEO_OUTPUT_TECHNOLOGY output_tech = DISPLAYCONFIG_OUTPUT_TECHNOLOGY_OTHER;
  bool is_primary = false;
};

struct RestoreVerificationResult {
  bool all_targets_active = true;
  bool primary_ok = true;
  size_t active_matched = 0;
  std::vector<UINT32> missing_targets;
};

bool same_luid(const LUID& a, const LUID& b) {
  return a.LowPart == b.LowPart && a.HighPart == b.HighPart;
}

bool find_source_mode_position(
    const DISPLAYCONFIG_PATH_INFO& path,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& modes,
    POINTL& out_pos) {
  const UINT32 idx = path.sourceInfo.modeInfoIdx;
  if (idx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID || idx >= modes.size()) {
    return false;
  }
  if (modes[idx].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) {
    return false;
  }
  out_pos = modes[idx].sourceMode.position;
  return true;
}

bool is_non_parsec_target(LUID adapter_id, UINT32 target_id) {
  return !is_parsec_target(adapter_id, target_id);
}

std::vector<PhysicalTargetExpectation> extract_physical_targets_filtered(
    const std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& modes,
    bool (*include_target)(LUID, UINT32)) {
  std::vector<PhysicalTargetExpectation> out;
  for (const auto& p : paths) {
    if ((p.flags & DISPLAYCONFIG_PATH_ACTIVE) == 0) {
      continue;
    }
    if (include_target && !include_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      continue;
    }
    const bool duplicate = std::any_of(out.begin(), out.end(), [&](const PhysicalTargetExpectation& e) {
      return same_luid(e.adapter_id, p.targetInfo.adapterId) && e.target_id == p.targetInfo.id;
    });
    if (duplicate) {
      continue;
    }
    POINTL pos{};
    const bool primary = find_source_mode_position(p, modes, pos) && pos.x == 0 && pos.y == 0;
    out.push_back(PhysicalTargetExpectation{
        p.targetInfo.adapterId,
        p.targetInfo.id,
        p.targetInfo.outputTechnology,
        primary,
    });
  }
  return out;
}

RestoreVerificationResult evaluate_restored_topology(
    const std::vector<PhysicalTargetExpectation>& expected,
    const std::vector<DISPLAYCONFIG_PATH_INFO>& active_paths,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& active_modes) {
  RestoreVerificationResult res;
  for (const auto& exp : expected) {
    const DISPLAYCONFIG_PATH_INFO* found = nullptr;
    for (const auto& p : active_paths) {
      if ((p.flags & DISPLAYCONFIG_PATH_ACTIVE) == 0) {
        continue;
      }
      if (same_luid(p.targetInfo.adapterId, exp.adapter_id) && p.targetInfo.id == exp.target_id) {
        found = &p;
        break;
      }
    }
    if (!found) {
      res.all_targets_active = false;
      res.missing_targets.push_back(exp.target_id);
      continue;
    }
    ++res.active_matched;
    if (exp.is_primary) {
      POINTL pos{};
      if (!find_source_mode_position(*found, active_modes, pos) || pos.x != 0 || pos.y != 0) {
        res.primary_ok = false;
      }
    }
  }
  return res;
}

void build_relaxed_timing_config(
    const std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& modes,
    bool clear_refresh_rate,
    std::vector<DISPLAYCONFIG_PATH_INFO>& out_paths,
    std::vector<DISPLAYCONFIG_MODE_INFO>& out_modes) {
  out_paths.clear();
  out_modes.clear();
  std::vector<UINT32> src_remap(modes.size(), DISPLAYCONFIG_PATH_MODE_IDX_INVALID);
  for (const auto& p : paths) {
    if ((p.flags & DISPLAYCONFIG_PATH_ACTIVE) == 0) {
      continue;
    }
    DISPLAYCONFIG_PATH_INFO copy = p;
    const UINT32 sidx = p.sourceInfo.modeInfoIdx;
    if (sidx != DISPLAYCONFIG_PATH_MODE_IDX_INVALID && sidx < modes.size() &&
        modes[sidx].infoType == DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) {
      if (src_remap[sidx] == DISPLAYCONFIG_PATH_MODE_IDX_INVALID) {
        src_remap[sidx] = static_cast<UINT32>(out_modes.size());
        out_modes.push_back(modes[sidx]);
      }
      copy.sourceInfo.modeInfoIdx = src_remap[sidx];
    } else {
      copy.sourceInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
    }
    // Drop saved target scanout timing index so the GPU driver can negotiate fresh DP timings.
    copy.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
    if (clear_refresh_rate) {
      copy.targetInfo.refreshRate = {0, 0};
      copy.targetInfo.scanLineOrdering = DISPLAYCONFIG_SCANLINE_ORDERING_UNSPECIFIED;
    }
    out_paths.push_back(copy);
  }
}

std::string format_target_ids(const std::vector<UINT32>& ids) {
  if (ids.empty()) {
    return "none";
  }
  std::string s;
  for (size_t i = 0; i < ids.size(); ++i) {
    if (i > 0) {
      s += ',';
    }
    s += std::to_string(ids[i]);
  }
  return s;
}

void wake_physical_displays() {
  sync_to_active_desktop();
  ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
  INPUT wake_in{};
  wake_in.type = INPUT_MOUSE;
  wake_in.mi.dwFlags = MOUSEEVENTF_MOVE;
  wake_in.mi.dx = 0;
  wake_in.mi.dy = 0;
  wake_in.mi.dwExtraInfo = static_cast<ULONG_PTR>(0x4C445152UL);
  ::SendInput(1, &wake_in, sizeof(wake_in));
}

bool any_expected_target_unavailable(
    const std::vector<PhysicalTargetExpectation>& expected,
    std::vector<UINT32>& out_unavailable) {
  out_unavailable.clear();
  std::vector<DISPLAYCONFIG_PATH_INFO> all_paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> all_modes;
  if (!query_display_config_paths(QDC_ALL_PATHS, all_paths, all_modes)) {
    return false;
  }
  for (const auto& exp : expected) {
    const bool avail = std::any_of(all_paths.begin(), all_paths.end(), [&](const DISPLAYCONFIG_PATH_INFO& p) {
      return same_luid(p.targetInfo.adapterId, exp.adapter_id) &&
             p.targetInfo.id == exp.target_id &&
             p.targetInfo.targetAvailable == TRUE;
    });
    if (!avail) {
      out_unavailable.push_back(exp.target_id);
    }
  }
  return !out_unavailable.empty();
}

bool restore_topology_buffers(
    const std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& modes) {
  const auto expected = extract_physical_targets_filtered(paths, modes, is_non_parsec_target);
  wake_physical_displays();

  if (!expected.empty()) {
    std::vector<UINT32> unavailable;
    if (any_expected_target_unavailable(expected, unavailable)) {
      std::fprintf(stderr,
                   "[vdd] waiting for physical display HPD wake (unavailable=%s)...\n",
                   format_target_ids(unavailable).c_str());
      const auto hpd_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1400);
      while (std::chrono::steady_clock::now() < hpd_deadline) {
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
        wake_physical_displays();
        if (!any_expected_target_unavailable(expected, unavailable)) {
          break;
        }
      }
    }
  }

  const auto apply_candidate = [&](int pass, LONG& out_rc) {
    sync_to_active_desktop();
    mark_topology_changed_now();
    if (!paths.empty() && !modes.empty()) {
      if (pass == 0 || pass == 1 || pass == 3) {
        std::vector<DISPLAYCONFIG_PATH_INFO> pcopy = paths;
        std::vector<DISPLAYCONFIG_MODE_INFO> mcopy = modes;
        UINT32 flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
        if (pass >= 1) {
          flags |= SDC_FORCE_MODE_ENUMERATION;
        }
        out_rc = ::SetDisplayConfig(
            static_cast<UINT32>(pcopy.size()),
            pcopy.data(),
            static_cast<UINT32>(mcopy.size()),
            mcopy.data(),
            flags);
        return;
      }
      if (pass == 2 || pass == 4) {
        std::vector<DISPLAYCONFIG_PATH_INFO> rpaths;
        std::vector<DISPLAYCONFIG_MODE_INFO> rmodes;
        build_relaxed_timing_config(paths, modes, pass == 4, rpaths, rmodes);
        if (!rpaths.empty() && !rmodes.empty()) {
          out_rc = ::SetDisplayConfig(
              static_cast<UINT32>(rpaths.size()),
              rpaths.data(),
              static_cast<UINT32>(rmodes.size()),
              rmodes.data(),
              SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES | SDC_FORCE_MODE_ENUMERATION);
          return;
        }
      }
    }
    out_rc = ::SetDisplayConfig(
        0, nullptr, 0, nullptr,
        SDC_APPLY | SDC_TOPOLOGY_EXTEND | SDC_ALLOW_PATH_ORDER_CHANGES |
            (pass > 0 ? SDC_FORCE_MODE_ENUMERATION : 0));
  };

  const bool fast_shutdown = VirtualDisplayManager::is_fast_shutdown_active();
  const int max_passes = fast_shutdown ? 1 : 5;
  bool last_rc_ok = false;
  for (int pass = 0; pass <= max_passes; ++pass) {
    LONG rc = ERROR_GEN_FAILURE;
    apply_candidate(pass, rc);
    last_rc_ok = (rc == ERROR_SUCCESS);
    const bool shutting_down = fast_shutdown || VirtualDisplayManager::is_fast_shutdown_active();
    std::this_thread::sleep_for(std::chrono::milliseconds(shutting_down ? 80 : (pass == 0 ? 220 : 350)));

    if (expected.empty()) {
      if (last_rc_ok || shutting_down) {
        return last_rc_ok;
      }
      continue;
    }

    std::vector<DISPLAYCONFIG_PATH_INFO> cur_paths;
    std::vector<DISPLAYCONFIG_MODE_INFO> cur_modes;
    if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, cur_paths, cur_modes)) {
      const auto v = evaluate_restored_topology(expected, cur_paths, cur_modes);
      if (v.all_targets_active && v.primary_ok) {
        if (pass > 0) {
          std::printf("[vdd] restored physical topology verified on pass=%d (active=%zu/%zu)\n",
                      pass, v.active_matched, expected.size());
          std::fflush(stdout);
        }
        return true;
      }
      std::fprintf(stderr,
                   "[vdd] restore pass=%d incomplete (rc=%ld active=%zu/%zu primary_ok=%d missing=%s)\n",
                   pass, rc, v.active_matched, expected.size(), v.primary_ok ? 1 : 0,
                   format_target_ids(v.missing_targets).c_str());
    } else {
      std::fprintf(stderr, "[vdd] restore pass=%d SetDisplayConfig rc=%ld (CCD query failed)\n", pass, rc);
    }

    if (shutting_down) {
      break;
    }
    wake_physical_displays();
    std::this_thread::sleep_for(std::chrono::milliseconds(250));
  }
  return last_rc_ok;
}

}  // namespace

VirtualDisplayManager::~VirtualDisplayManager() {
  deactivate();
}

bool VirtualDisplayManager::is_driver_ready() {
  return parsec_vdd::QueryDeviceStatus(&parsec_vdd::VDD_CLASS_GUID, parsec_vdd::VDD_HARDWARE_ID) ==
         parsec_vdd::DEVICE_OK;
}

bool VirtualDisplayManager::ensure_driver_ready_with_recovery() {
  parsec_vdd::DeviceStatus st =
      parsec_vdd::QueryDeviceStatus(&parsec_vdd::VDD_CLASS_GUID, parsec_vdd::VDD_HARDWARE_ID);
  if (st == parsec_vdd::DEVICE_OK) {
    return true;
  }
  if (st == parsec_vdd::DEVICE_NOT_INSTALLED) {
    return false;
  }
  int64_t now = steady_now_ms();
  int64_t prev = g_last_driver_recover_steady_ms.load();
  if (prev > 0 && (now - prev) < 15000) {
    return false;
  }
  if (!g_last_driver_recover_steady_ms.compare_exchange_strong(prev, now)) {
    return is_driver_ready();
  }

  // Avoid DICS_DISABLE while UMDF DriverFrameworks is restarting a crashed WUDFHost;
  // that deadlocks SetupDi on PnP removal locks for ~60s and counts against UMDF crash limits.
  if (st == parsec_vdd::DEVICE_DISABLED) {
    std::printf("[vdd] ParsecVDA device disabled (status=%d), enabling PnP device node...\n",
                static_cast<int>(st));
    std::fflush(stdout);
    change_parsec_vdd_devnode_state(DICS_ENABLE);
  } else {
    std::fprintf(stderr,
                 "[vdd] ParsecVDA device temporarily unavailable (status=%d), waiting briefly for UMDF recovery...\n",
                 static_cast<int>(st));
  }
  for (int i = 0; i < 4; ++i) {
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
    if (is_driver_ready()) {
      mark_topology_changed_now();
      std::printf("[vdd] ParsecVDA device recovered cleanly (%dms)\n", (i + 1) * 150);
      std::fflush(stdout);
      return true;
    }
  }

  // If UMDF already exhausted its automatic restarts and left the adapter offline (e.g. Code 43),
  // perform a cooldown-guarded PnP disable/enable cycle once clear of any recent topology change.
  const parsec_vdd::DeviceStatus after_wait =
      parsec_vdd::QueryDeviceStatus(&parsec_vdd::VDD_CLASS_GUID, parsec_vdd::VDD_HARDWARE_ID);
  const int64_t topo_ms = g_last_topology_steady_ms.load();
  const int64_t reset_prev = g_last_driver_pnp_reset_steady_ms.load();
  const int64_t reset_now = steady_now_ms();
  if ((after_wait == parsec_vdd::DEVICE_DRIVER_ERROR ||
       after_wait == parsec_vdd::DEVICE_UNKNOWN_PROBLEM) &&
      (topo_ms <= 0 || (reset_now - topo_ms) >= 4000) &&
      (reset_prev <= 0 || (reset_now - reset_prev) >= 60000)) {
    g_last_driver_pnp_reset_steady_ms.store(reset_now);
    std::printf("[vdd] ParsecVDA offline (status=%d), attempting PnP disable/enable reset...\n",
                static_cast<int>(after_wait));
    std::fflush(stdout);
    if (restart_parsec_vdd_devnode_cycle()) {
      for (int i = 0; i < 10; ++i) {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        if (is_driver_ready()) {
          mark_topology_changed_now();
          std::printf("[vdd] ParsecVDA device recovered after PnP reset (%dms)\n", (i + 1) * 150);
          std::fflush(stdout);
          return true;
        }
      }
    }
    const parsec_vdd::DeviceStatus after_reset =
        parsec_vdd::QueryDeviceStatus(&parsec_vdd::VDD_CLASS_GUID, parsec_vdd::VDD_HARDWARE_ID);
    std::fprintf(stderr, "[vdd] ParsecVDA PnP reset completed with status=%d\n", static_cast<int>(after_reset));
  }
  return is_driver_ready();
}

void VirtualDisplayManager::query_active_display_counts(size_t& out_physical, size_t& out_vdd) {
  out_physical = 0;
  out_vdd = 0;
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    return;
  }
  for (const auto& p : paths) {
    if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      ++out_vdd;
    } else {
      ++out_physical;
    }
  }
}

bool VirtualDisplayManager::is_default_desktop_active() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, GENERIC_READ);
  }
  if (!desk) {
    return false;
  }
  wchar_t name[128]{};
  DWORD needed = 0;
  BOOL ok = ::GetUserObjectInformationW(desk, UOI_NAME, name, sizeof(name), &needed);
  ::CloseDesktop(desk);
  return ok && _wcsicmp(name, L"Default") == 0;
}

bool VirtualDisplayManager::is_privacy_screensaver_configured() {
  wchar_t prog_data[MAX_PATH]{};
  std::wstring path;
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 48) {
    path = std::wstring(prog_data) + L"\\ldq-remote\\privacy_active.conf";
  } else {
    wchar_t tmp[MAX_PATH]{};
    ::GetTempPathW(MAX_PATH, tmp);
    path = std::wstring(tmp) + L"privacy_active.conf";
  }
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr,
                            OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) {
    return false;
  }
  char buf[2048]{};
  DWORD nread = 0;
  BOOL ok = ::ReadFile(hf, buf, sizeof(buf) - 1, &nread, nullptr);
  ::CloseHandle(hf);
  if (!ok || nread == 0) return false;
  std::string data(buf, nread);
  size_t pos = 0;
  while (pos < data.size()) {
    size_t nl = data.find('\n', pos);
    std::string line = (nl == std::string::npos) ? data.substr(pos) : data.substr(pos, nl - pos);
    pos = (nl == std::string::npos) ? data.size() : nl + 1;
    if (!line.empty() && line.back() == '\r') line.pop_back();
    if (line.rfind("mode=", 0) == 0) {
      return line.substr(5) == "screensaver";
    }
  }
  return false;
}

std::wstring VirtualDisplayManager::backup_file_path() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 32) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir + L"\\display_backup.bin";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"ldq-display-backup.bin";
}

bool VirtualDisplayManager::write_backup_file(
    const std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    const std::vector<DISPLAYCONFIG_MODE_INFO>& modes) {
  if (paths.empty() || modes.empty()) return false;
  std::wstring path = backup_file_path();
  std::wstring tmp_path = path + L".tmp";
  HANDLE hf = ::CreateFileW(
      tmp_path.c_str(),
      GENERIC_WRITE,
      0,
      nullptr,
      CREATE_ALWAYS,
      FILE_ATTRIBUTE_NORMAL | FILE_FLAG_WRITE_THROUGH,
      nullptr);
  if (hf == INVALID_HANDLE_VALUE) return false;

  struct Header {
    uint32_t magic;
    uint32_t version;
    uint32_t num_paths;
    uint32_t num_modes;
  } hdr{
      kBackupMagic,
      kBackupVersion,
      static_cast<uint32_t>(paths.size()),
      static_cast<uint32_t>(modes.size()),
  };
  DWORD written = 0;
  BOOL ok = ::WriteFile(hf, &hdr, sizeof(hdr), &written, nullptr) &&
            ::WriteFile(hf, paths.data(), static_cast<DWORD>(paths.size() * sizeof(DISPLAYCONFIG_PATH_INFO)), &written, nullptr) &&
            ::WriteFile(hf, modes.data(), static_cast<DWORD>(modes.size() * sizeof(DISPLAYCONFIG_MODE_INFO)), &written, nullptr);
  if (ok) {
    ::FlushFileBuffers(hf);
  }
  ::CloseHandle(hf);
  if (!ok) {
    ::DeleteFileW(tmp_path.c_str());
    return false;
  }
  if (!::MoveFileExW(tmp_path.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) {
    ::DeleteFileW(tmp_path.c_str());
    return false;
  }
  return true;
}

bool VirtualDisplayManager::read_backup_file(
    std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    std::vector<DISPLAYCONFIG_MODE_INFO>& modes) {
  std::wstring path = backup_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) return false;

  struct Header {
    uint32_t magic;
    uint32_t version;
    uint32_t num_paths;
    uint32_t num_modes;
  } hdr{};
  DWORD read_bytes = 0;
  if (!::ReadFile(hf, &hdr, sizeof(hdr), &read_bytes, nullptr) ||
      read_bytes != sizeof(hdr) ||
      hdr.magic != kBackupMagic ||
      hdr.version != kBackupVersion ||
      hdr.num_paths == 0 ||
      hdr.num_paths > 64 ||
      hdr.num_modes == 0 ||
      hdr.num_modes > 256) {
    ::CloseHandle(hf);
    delete_backup_file();
    return false;
  }

  paths.resize(hdr.num_paths);
  modes.resize(hdr.num_modes);
  DWORD pbytes = hdr.num_paths * static_cast<DWORD>(sizeof(DISPLAYCONFIG_PATH_INFO));
  DWORD mbytes = hdr.num_modes * static_cast<DWORD>(sizeof(DISPLAYCONFIG_MODE_INFO));
  BOOL ok = ::ReadFile(hf, paths.data(), pbytes, &read_bytes, nullptr) && read_bytes == pbytes &&
            ::ReadFile(hf, modes.data(), mbytes, &read_bytes, nullptr) && read_bytes == mbytes;
  ::CloseHandle(hf);
  if (!ok) {
    delete_backup_file();
    return false;
  }
  return true;
}

void VirtualDisplayManager::delete_backup_file() {
  std::wstring path = backup_file_path();
  ::DeleteFileW(path.c_str());
}

bool VirtualDisplayManager::restore_backup_if_present() {
  bool restored_any = false;
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (read_backup_file(paths, modes)) {
    std::printf("[vdd] restoring physical display topology from crash/privacy backup...\n");
    std::fflush(stdout);
    bool ok = restore_topology_buffers(paths, modes);
    delete_backup_file();
    restored_any = ok;
  }
  if (restore_physical_override_backup_if_present()) {
    restored_any = true;
  }
  return restored_any;
}

namespace {

std::atomic<bool> g_vdd_fast_shutdown{false};
std::atomic<uint64_t> g_vdd_open_timeout_until_ms{0};

constexpr DWORD kVddOpenDeviceTimeoutMs = 3000;
constexpr uint64_t kVddOpenTimeoutCooldownMs = 30000;

}  // namespace

void VirtualDisplayManager::set_fast_shutdown(bool enabled) {
  g_vdd_fast_shutdown.store(enabled, std::memory_order_release);
}

bool VirtualDisplayManager::is_fast_shutdown_active() {
  return g_vdd_fast_shutdown.load(std::memory_order_acquire);
}

bool VirtualDisplayManager::is_open_cooldown_active() {
  const uint64_t until = g_vdd_open_timeout_until_ms.load(std::memory_order_acquire);
  if (until == 0) return false;
  return ::GetTickCount64() < until;
}

bool VirtualDisplayManager::open_and_start_keepalive() {
  if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
    return true;
  }
  if (is_open_cooldown_active()) {
    std::fprintf(stderr, "[vdd] OpenDeviceHandle skipped during timeout cooldown (driver/WUDFHost recovery window)\n");
    return false;
  }
  HANDLE h = parsec_vdd::OpenDeviceHandleWithTimeout(&parsec_vdd::VDD_ADAPTER_GUID, kVddOpenDeviceTimeoutMs);
  if (!h || h == INVALID_HANDLE_VALUE) {
    const DWORD err = ::GetLastError();
    if (err == ERROR_TIMEOUT) {
      g_vdd_open_timeout_until_ms.store(::GetTickCount64() + kVddOpenTimeoutCooldownMs, std::memory_order_release);
      std::fprintf(stderr, "[vdd] OpenDeviceHandle timed out after %lums (ParsecVDA/WUDFHost wedged); cooling down %llums and falling back\n",
                   static_cast<unsigned long>(kVddOpenDeviceTimeoutMs),
                   static_cast<unsigned long long>(kVddOpenTimeoutCooldownMs));
    } else {
      std::fprintf(stderr, "[vdd] OpenDeviceHandle failed (err=%lu)\n", static_cast<unsigned long>(err));
    }
    return false;
  }
  g_vdd_open_timeout_until_ms.store(0, std::memory_order_release);
  vdd_handle_ = h;
  {
    std::lock_guard<std::mutex> lk(ioctl_mu_);
    parsec_vdd::VddUpdate(static_cast<HANDLE>(vdd_handle_));
  }
  keepalive_stop_ = false;
  keepalive_thread_ = std::thread([this]() {
    std::unique_lock<std::mutex> klk(keepalive_mu_);
    while (!keepalive_cv_.wait_for(klk, std::chrono::milliseconds(40), [&]() { return keepalive_stop_.load(); })) {
      klk.unlock();
      {
        std::lock_guard<std::mutex> lk(ioctl_mu_);
        if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
          parsec_vdd::VddUpdate(static_cast<HANDLE>(vdd_handle_));
        }
      }
      klk.lock();
    }
  });
  return true;
}

namespace {

int add_vdd_display_with_retry(HANDLE vdd_handle, std::mutex& ioctl_mu, const char* context) {
  for (int attempt = 0; attempt < 3; ++attempt) {
    if (attempt > 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(450));
      std::lock_guard<std::mutex> lk(ioctl_mu);
      if (vdd_handle && vdd_handle != INVALID_HANDLE_VALUE) {
        parsec_vdd::VddUpdate(vdd_handle);
      }
    }
    int idx = -1;
    DWORD last_err = 0;
    {
      std::lock_guard<std::mutex> lk(ioctl_mu);
      ::SetLastError(0);
      idx = parsec_vdd::VddAddDisplay(vdd_handle);
      last_err = ::GetLastError();
    }
    if (idx >= 0) {
      return idx;
    }
    std::fprintf(stderr, "[vdd] VddAddDisplay failed (%s attempt=%d/3 err=%lu)\n",
                 context, attempt + 1, static_cast<unsigned long>(last_err));
  }
  return -1;
}

}  // namespace

bool VirtualDisplayManager::replug_vdd_monitor() {
  if (backup_paths_.empty()) {
    snapshot_physical_topology();
  }
  if (keeper_backed_) {
    (void)keeper_.release();
    keeper_backed_ = false;
    mark_topology_changed_now();
    vdd_index_ = -1;
  } else if (vdd_index_ >= 0 && vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
    {
      std::lock_guard<std::mutex> lk(ioctl_mu_);
      parsec_vdd::VddRemoveDisplay(static_cast<HANDLE>(vdd_handle_), vdd_index_);
    }
    mark_topology_changed_now();
    vdd_index_ = -1;
  }
  vdd_gdi_device_.clear();
  rejected_hz_w_ = rejected_hz_h_ = rejected_hz_cur_ = rejected_hz_req_ = 0;
  stop_keepalive_and_close();

  for (int cycle = 0; cycle < 2; ++cycle) {
    if (!ensure_driver_ready_with_recovery()) {
      std::fprintf(stderr, "[vdd] replug aborted: ParsecVDA driver not ready\n");
      return false;
    }
    wait_topology_cooldown(cycle == 0 ? 1000 : 1200);
    if (keeper_.ensure_connected(true)) {
      KeeperStatus kst{};
      int k_idx = -1;
      bool k_reused = false;
      if (keeper_.claim(kst) && keeper_.ensure_vdd(k_idx, k_reused) && k_idx >= 0) {
        keeper_backed_ = true;
        vdd_index_ = k_idx;
        std::printf("[vdd] re-plugged virtual display index=%d via keeper (reused=%d)\n", vdd_index_, k_reused ? 1 : 0);
        std::fflush(stdout);
        mark_topology_changed_now();
        std::this_thread::sleep_for(std::chrono::milliseconds(k_reused ? 40 : 200));
        return true;
      }
      keeper_.disconnect();
    }
    if (!open_and_start_keepalive()) {
      return false;
    }
    vdd_index_ = add_vdd_display_with_retry(static_cast<HANDLE>(vdd_handle_), ioctl_mu_, cycle == 0 ? "replug" : "replug-reopen");
    if (vdd_index_ >= 0) {
      std::printf("[vdd] re-plugged virtual display index=%d\n", vdd_index_);
      std::fflush(stdout);
      mark_topology_changed_now();
      std::this_thread::sleep_for(std::chrono::milliseconds(200));
      return true;
    }
    stop_keepalive_and_close();
    if (cycle == 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(400));
    }
  }
  return false;
}

void VirtualDisplayManager::stop_keepalive_and_close() {
  {
    std::lock_guard<std::mutex> klk(keepalive_mu_);
    keepalive_stop_ = true;
  }
  keepalive_cv_.notify_all();
  if (keepalive_thread_.joinable()) {
    keepalive_thread_.join();
  }
  std::lock_guard<std::mutex> lk(ioctl_mu_);
  if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
    parsec_vdd::CloseDeviceHandle(static_cast<HANDLE>(vdd_handle_));
    vdd_handle_ = nullptr;
  }
}

bool VirtualDisplayManager::snapshot_physical_topology() {
  sync_to_active_desktop();
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    return false;
  }
  bool has_physical = false;
  for (const auto& p : paths) {
    if (!is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      has_physical = true;
      break;
    }
  }
  if (!has_physical) {
    // Do not overwrite physical backup with a Parsec-only state if a backup file already exists.
    std::vector<DISPLAYCONFIG_PATH_INFO> disk_paths;
    std::vector<DISPLAYCONFIG_MODE_INFO> disk_modes;
    if (read_backup_file(disk_paths, disk_modes)) {
      backup_paths_ = std::move(disk_paths);
      backup_modes_ = std::move(disk_modes);
      return true;
    }
    return false;
  }
  backup_paths_ = std::move(paths);
  backup_modes_ = std::move(modes);
  write_backup_file(backup_paths_, backup_modes_);
  return true;
}

bool VirtualDisplayManager::find_vdd_target_path(
    DISPLAYCONFIG_PATH_INFO& out_path,
    std::wstring& out_gdi_device) {
  for (int i = 0; i < 24; ++i) {
    if (query_all_paths_vdd_info(vdd_index_, out_path, out_gdi_device, true)) {
      return true;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
  }
  return query_all_paths_vdd_info(vdd_index_, out_path, out_gdi_device, false);
}

void VirtualDisplayManager::wait_topology_cooldown(int min_ms) {
  wait_global_topology_cooldown(min_ms);
  if (!has_topology_timestamp_ || min_ms <= 0) return;
  auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(
      std::chrono::steady_clock::now() - last_topology_change_at_);
  if (elapsed.count() < min_ms) {
    std::this_thread::sleep_for(std::chrono::milliseconds(min_ms - elapsed.count()));
  }
}

bool set_display_config_best_effort(
    std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
    std::vector<DISPLAYCONFIG_MODE_INFO>& modes,
    UINT32 base_flags,
    bool persist_to_db,
    LONG& out_rc) {
  const UINT32 num_paths = static_cast<UINT32>(paths.size());
  const UINT32 num_modes = static_cast<UINT32>(modes.size());
  DISPLAYCONFIG_MODE_INFO* mode_ptr = modes.empty() ? nullptr : modes.data();
  if (persist_to_db) {
    out_rc = ::SetDisplayConfig(num_paths, paths.data(), num_modes, mode_ptr, base_flags | SDC_SAVE_TO_DATABASE);
    if (out_rc == ERROR_SUCCESS) {
      return true;
    }
  }
  out_rc = ::SetDisplayConfig(num_paths, paths.data(), num_modes, mode_ptr, base_flags);
  return out_rc == ERROR_SUCCESS;
}

bool VirtualDisplayManager::apply_topology(bool privacy_mode, uint32_t req_w, uint32_t req_h) {
  sync_to_active_desktop();
  const bool persist_to_db = is_default_desktop_active();

  for (int pass = 0; pass < 3; ++pass) {
    if (pass > 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(300));
    }

    DISPLAYCONFIG_PATH_INFO vdd_path{};
    std::wstring gdi_name;
    if (!find_vdd_target_path(vdd_path, gdi_name)) {
      std::fprintf(stderr, "[vdd] failed to locate ParsecVDA display target path\n");
      return false;
    }

    vdd_path.flags = DISPLAYCONFIG_PATH_ACTIVE;
    vdd_path.sourceInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
    vdd_path.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
    if (privacy_mode) {
      vdd_path.targetInfo.rotation = DISPLAYCONFIG_ROTATION_IDENTITY;
      vdd_path.targetInfo.scaling = DISPLAYCONFIG_SCALING_IDENTITY;
    }

    std::vector<DISPLAYCONFIG_PATH_INFO> apply_paths;
    std::vector<DISPLAYCONFIG_MODE_INFO> apply_modes;
    if (privacy_mode) {
      if (req_w >= 320 && req_h >= 240) {
        DISPLAYCONFIG_MODE_INFO src_mode{};
        src_mode.infoType = DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE;
        src_mode.id = vdd_path.sourceInfo.id;
        src_mode.adapterId = vdd_path.sourceInfo.adapterId;
        src_mode.sourceMode.width = req_w;
        src_mode.sourceMode.height = req_h;
        src_mode.sourceMode.pixelFormat = DISPLAYCONFIG_PIXELFORMAT_32BPP;
        src_mode.sourceMode.position = {0, 0};
        apply_modes.push_back(src_mode);
        vdd_path.sourceInfo.modeInfoIdx = 0;
      }
      apply_paths.push_back(vdd_path);
    } else {
      for (auto p : backup_paths_) {
        if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
          continue;
        }
        p.flags = DISPLAYCONFIG_PATH_ACTIVE;
        p.sourceInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
        p.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
        apply_paths.push_back(p);
      }
      apply_paths.push_back(vdd_path);
    }

    LONG rc = ERROR_GEN_FAILURE;
    bool used_modes = false;
    if (!apply_modes.empty()) {
      // Persist {connected display set} privacy/extended topology in Windows' CCD DB so TMM/DP
      // hotplug events do not asynchronously snap back to an older multi-monitor profile.
      if (set_display_config_best_effort(
              apply_paths, apply_modes,
              SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES | SDC_NO_OPTIMIZATION,
              persist_to_db, rc)) {
        used_modes = true;
      } else {
        std::fprintf(stderr, "[vdd] SetDisplayConfig(with modes + NO_OPT) rc=%ld\n", rc);
        if (set_display_config_best_effort(
                apply_paths, apply_modes,
                SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES,
                persist_to_db, rc)) {
          used_modes = true;
        } else {
          std::fprintf(stderr, "[vdd] SetDisplayConfig(with modes) rc=%ld\n", rc);
        }
      }
    }
    if (rc != ERROR_SUCCESS) {
      for (auto& p : apply_paths) {
        p.sourceInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
        p.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
      }
      std::vector<DISPLAYCONFIG_MODE_INFO> empty_modes;
      if (!set_display_config_best_effort(
              apply_paths, empty_modes,
              SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES | SDC_NO_OPTIMIZATION,
              persist_to_db, rc)) {
        set_display_config_best_effort(
            apply_paths, empty_modes,
            SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES,
            persist_to_db, rc);
      }
    }
    if (rc != ERROR_SUCCESS) {
      std::fprintf(stderr, "[vdd] SetDisplayConfig(privacy=%d, pass=%d) failed: rc=%ld\n",
                   privacy_mode ? 1 : 0, pass, rc);
      continue;
    }

    std::printf("[vdd] apply_topology SetDisplayConfig ok (privacy=%d pass=%d paths=%zu used_modes=%d)\n",
                privacy_mode ? 1 : 0, pass, apply_paths.size(), used_modes ? 1 : 0);
    std::fflush(stdout);
    mark_topology_changed_now();
    last_topology_change_at_ = std::chrono::steady_clock::now();
    has_topology_timestamp_ = true;
    std::this_thread::sleep_for(std::chrono::milliseconds(80));

    bool vdd_found = false;
    bool gdi_ready = false;
    size_t last_phys_cnt = 0;
    for (int i = 0; i < 14; ++i) {
      std::vector<DISPLAYCONFIG_PATH_INFO> active_paths;
      std::vector<DISPLAYCONFIG_MODE_INFO> active_modes;
      if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, active_paths, active_modes)) {
        last_phys_cnt = 0;
        for (const auto& p : active_paths) {
          if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
            std::wstring name = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
            if (!name.empty()) {
              vdd_gdi_device_ = name;
              vdd_found = true;
              DEVMODEW chk{};
              chk.dmSize = sizeof(chk);
              gdi_ready = (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &chk) != FALSE) &&
                          chk.dmPelsWidth > 0 && chk.dmPelsHeight > 0;
            }
          } else {
            ++last_phys_cnt;
          }
        }
        if (vdd_found && gdi_ready && (!privacy_mode || last_phys_cnt == 0)) {
          topology_modified_ = true;
          privacy_active_ = privacy_mode;
          return true;
        }
      }
      std::this_thread::sleep_for(std::chrono::milliseconds(50));
    }

    std::fprintf(stderr, "[vdd] apply_topology pass=%d privacy=%d incomplete: vdd_found=%d gdi=%d active_phys=%zu\n",
                 pass, privacy_mode ? 1 : 0, vdd_found ? 1 : 0, gdi_ready ? 1 : 0, last_phys_cnt);
    if (vdd_found && gdi_ready && !privacy_mode) {
      topology_modified_ = true;
      privacy_active_ = false;
      return true;
    }
  }
  return false;
}

bool VirtualDisplayManager::is_primary_active() const {
  if (vdd_index_ < 0 || vdd_gdi_device_.empty()) return false;
  DEVMODEW dm{};
  dm.dmSize = sizeof(dm);
  if (!::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &dm)) {
    return false;
  }
  return dm.dmPosition.x == 0 && dm.dmPosition.y == 0 && dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0;
}

bool VirtualDisplayManager::query_active_mode_size(uint32_t& out_w, uint32_t& out_h) const {
  out_w = 0;
  out_h = 0;
  const std::wstring& dev = active_gdi_device();
  if (dev.empty()) return false;
  DEVMODEW dm{};
  dm.dmSize = sizeof(dm);
  if (!::EnumDisplaySettingsW(dev.c_str(), ENUM_CURRENT_SETTINGS, &dm)) {
    return false;
  }
  out_w = static_cast<uint32_t>(dm.dmPelsWidth);
  out_h = static_cast<uint32_t>(dm.dmPelsHeight);
  return out_w > 0 && out_h > 0;
}

namespace {

bool persist_active_ccd_mode_to_db(
    const std::wstring& vdd_gdi,
    uint32_t expected_w,
    uint32_t expected_h) {
  if (vdd_gdi.empty() || !VirtualDisplayManager::is_default_desktop_active()) {
    return false;
  }
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }
  bool matched_vdd = false;
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (_wcsicmp(gdi.c_str(), vdd_gdi.c_str()) != 0) continue;
    if (p.sourceInfo.modeInfoIdx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
        p.sourceInfo.modeInfoIdx >= modes.size()) {
      return false;
    }
    const auto& sm = modes[p.sourceInfo.modeInfoIdx];
    if (sm.infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE ||
        sm.sourceMode.width != expected_w ||
        sm.sourceMode.height != expected_h) {
      return false;
    }
    matched_vdd = true;
    break;
  }
  if (!matched_vdd) {
    return false;
  }
  LONG rc = ::SetDisplayConfig(
      static_cast<UINT32>(paths.size()),
      paths.data(),
      static_cast<UINT32>(modes.size()),
      modes.data(),
      SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_NO_OPTIMIZATION | SDC_SAVE_TO_DATABASE);
  std::printf("[vdd] persist active CCD mode (%ux%u dev=%ls) rc=%ld\n",
              expected_w, expected_h, vdd_gdi.c_str(), rc);
  std::fflush(stdout);
  return rc == ERROR_SUCCESS;
}

bool make_vdd_primary_atomic(const std::wstring& vdd_gdi, const DEVMODEW& target_dm) {
  std::vector<DISPLAYCONFIG_PATH_INFO> active_paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> active_modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, active_paths, active_modes)) {
    return false;
  }

  std::vector<std::wstring> other_gdis;
  for (const auto& p : active_paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (gdi.empty() || _wcsicmp(gdi.c_str(), vdd_gdi.c_str()) == 0) continue;
    bool dup = false;
    for (const auto& existing : other_gdis) {
      if (_wcsicmp(existing.c_str(), gdi.c_str()) == 0) {
        dup = true;
        break;
      }
    }
    if (!dup) other_gdis.push_back(gdi);
  }

  DEVMODEW vdd_apply = target_dm;
  vdd_apply.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL | DM_POSITION;
  vdd_apply.dmPosition = {0, 0};

  LONG r1 = ::ChangeDisplaySettingsExW(
      vdd_gdi.c_str(),
      &vdd_apply,
      nullptr,
      CDS_SET_PRIMARY | CDS_NORESET,
      nullptr);
  if (r1 != DISP_CHANGE_SUCCESSFUL) {
    std::fprintf(stderr, "[vdd] atomic primary stage failed (%ls rc=%ld)\n", vdd_gdi.c_str(), r1);
    return false;
  }

  LONG next_x = static_cast<LONG>(std::max<DWORD>(640, target_dm.dmPelsWidth));
  for (const auto& og : other_gdis) {
    DEVMODEW odm{};
    odm.dmSize = sizeof(odm);
    if (!::EnumDisplaySettingsW(og.c_str(), ENUM_CURRENT_SETTINGS, &odm)) {
      continue;
    }
    odm.dmFields = DM_POSITION | DM_PELSWIDTH | DM_PELSHEIGHT;
    odm.dmPosition = {next_x, 0};
    next_x += static_cast<LONG>(std::max<DWORD>(640, odm.dmPelsWidth));
    LONG ro = ::ChangeDisplaySettingsExW(og.c_str(), &odm, nullptr, CDS_NORESET, nullptr);
    if (ro != DISP_CHANGE_SUCCESSFUL) {
      std::fprintf(stderr, "[vdd] atomic secondary shift failed (%ls rc=%ld)\n", og.c_str(), ro);
    }
  }

  LONG rc_commit = ::ChangeDisplaySettingsExW(nullptr, nullptr, nullptr, 0, nullptr);
  std::printf("[vdd] atomic primary commit (%ls, others=%zu) rc=%ld\n",
              vdd_gdi.c_str(), other_gdis.size(), rc_commit);
  std::fflush(stdout);
  return rc_commit == DISP_CHANGE_SUCCESSFUL;
}

bool promote_vdd_primary_via_ccd(uint32_t req_w, uint32_t req_h, bool privacy_mode) {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }

  int vdd_path_idx = -1;
  int vdd_src_mode_idx = -1;
  std::vector<int> other_src_mode_indices;
  for (size_t pi = 0; pi < paths.size(); ++pi) {
    const auto& p = paths[pi];
    if (p.sourceInfo.modeInfoIdx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
        p.sourceInfo.modeInfoIdx >= modes.size()) {
      continue;
    }
    int idx = static_cast<int>(p.sourceInfo.modeInfoIdx);
    if (modes[idx].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) {
      continue;
    }
    if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      vdd_path_idx = static_cast<int>(pi);
      vdd_src_mode_idx = idx;
    } else if (std::find(other_src_mode_indices.begin(), other_src_mode_indices.end(), idx) ==
               other_src_mode_indices.end()) {
      other_src_mode_indices.push_back(idx);
    }
  }
  if (vdd_path_idx < 0 || vdd_src_mode_idx < 0) {
    return false;
  }

  if (privacy_mode) {
    DISPLAYCONFIG_PATH_INFO only_path = paths[vdd_path_idx];
    DISPLAYCONFIG_MODE_INFO only_mode = modes[vdd_src_mode_idx];
    if (req_w >= 320 && req_h >= 240) {
      only_mode.sourceMode.width = req_w;
      only_mode.sourceMode.height = req_h;
    }
    only_mode.sourceMode.position = {0, 0};
    only_path.flags = DISPLAYCONFIG_PATH_ACTIVE;
    only_path.sourceInfo.modeInfoIdx = 0;
    only_path.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
    only_path.targetInfo.rotation = DISPLAYCONFIG_ROTATION_IDENTITY;
    only_path.targetInfo.scaling = DISPLAYCONFIG_SCALING_IDENTITY;
    const UINT32 base_flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
    LONG rc = ::SetDisplayConfig(1, &only_path, 1, &only_mode, base_flags | SDC_SAVE_TO_DATABASE);
    if (rc != ERROR_SUCCESS) {
      rc = ::SetDisplayConfig(1, &only_path, 1, &only_mode, base_flags);
    }
    mark_topology_changed_now();
    std::printf("[vdd] CCD privacy promote (%ux%u) rc=%ld\n",
                only_mode.sourceMode.width, only_mode.sourceMode.height, rc);
    std::fflush(stdout);
    return rc == ERROR_SUCCESS;
  }

  if (req_w >= 320 && req_h >= 240) {
    modes[vdd_src_mode_idx].sourceMode.width = req_w;
    modes[vdd_src_mode_idx].sourceMode.height = req_h;
  }
  modes[vdd_src_mode_idx].sourceMode.position = {0, 0};

  LONG next_x = static_cast<LONG>(std::max<UINT32>(640, modes[vdd_src_mode_idx].sourceMode.width));
  for (int idx : other_src_mode_indices) {
    if (idx == vdd_src_mode_idx) continue;
    modes[idx].sourceMode.position = {next_x, 0};
    next_x += static_cast<LONG>(std::max<UINT32>(640, modes[idx].sourceMode.width));
  }

  const UINT32 base_flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
  LONG rc = ::SetDisplayConfig(
      static_cast<UINT32>(paths.size()),
      paths.data(),
      static_cast<UINT32>(modes.size()),
      modes.data(),
      base_flags | SDC_SAVE_TO_DATABASE);
  if (rc != ERROR_SUCCESS) {
    rc = ::SetDisplayConfig(
        static_cast<UINT32>(paths.size()),
        paths.data(),
        static_cast<UINT32>(modes.size()),
        modes.data(),
        base_flags);
  }
  mark_topology_changed_now();
  std::printf("[vdd] CCD primary promote (%ux%u, others=%zu) rc=%ld\n",
              modes[vdd_src_mode_idx].sourceMode.width,
              modes[vdd_src_mode_idx].sourceMode.height,
              other_src_mode_indices.size(),
              rc);
  std::fflush(stdout);
  return rc == ERROR_SUCCESS;
}

void compute_extend_display_position(
    const std::vector<DesktopRect>& physical_rects,
    uint32_t vdd_w,
    uint32_t vdd_h,
    uint8_t placement,
    POINTL& out_pos) {
  if (physical_rects.empty()) {
    out_pos = {0, 0};
    return;
  }
  LONG min_x = physical_rects[0].left;
  LONG min_y = physical_rects[0].top;
  LONG max_x = physical_rects[0].left + physical_rects[0].width;
  LONG max_y = physical_rects[0].top + physical_rects[0].height;
  LONG prim_x = physical_rects[0].left;
  LONG prim_y = physical_rects[0].top;
  bool found_origin = (physical_rects[0].left == 0 && physical_rects[0].top == 0);
  for (size_t i = 1; i < physical_rects.size(); ++i) {
    const DesktopRect& r = physical_rects[i];
    min_x = std::min<LONG>(min_x, r.left);
    min_y = std::min<LONG>(min_y, r.top);
    max_x = std::max<LONG>(max_x, r.left + r.width);
    max_y = std::max<LONG>(max_y, r.top + r.height);
    if (!found_origin && r.left == 0 && r.top == 0) {
      prim_x = 0;
      prim_y = 0;
      found_origin = true;
    }
  }
  switch (placement) {
    case 1: // LEFT
      out_pos = {min_x - static_cast<LONG>(vdd_w), prim_y};
      break;
    case 2: // TOP
      out_pos = {prim_x, min_y - static_cast<LONG>(vdd_h)};
      break;
    case 3: // BOTTOM
      out_pos = {prim_x, max_y};
      break;
    case 0: // RIGHT
    default:
      out_pos = {max_x, prim_y};
      break;
  }
}

void collect_active_physical_rects(
    std::vector<DesktopRect>& out_rects,
    std::vector<std::wstring>* out_gdis = nullptr) {
  out_rects.clear();
  if (out_gdis) out_gdis->clear();
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    return;
  }
  std::vector<std::wstring> seen_gdis;
  for (const auto& p : paths) {
    if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      continue;
    }
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (gdi.empty()) continue;
    bool dup = false;
    for (const auto& sg : seen_gdis) {
      if (_wcsicmp(sg.c_str(), gdi.c_str()) == 0) {
        dup = true;
        break;
      }
    }
    if (dup) continue;
    seen_gdis.push_back(gdi);
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (::EnumDisplaySettingsW(gdi.c_str(), ENUM_CURRENT_SETTINGS, &dm) &&
        dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0) {
      out_rects.push_back(DesktopRect{
          dm.dmPosition.x,
          dm.dmPosition.y,
          static_cast<int>(dm.dmPelsWidth),
          static_cast<int>(dm.dmPelsHeight),
      });
      if (out_gdis) out_gdis->push_back(gdi);
    }
  }
}

bool position_extend_via_ccd(
    uint32_t req_w,
    uint32_t req_h,
    const POINTL& target_pos) {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }
  int vdd_src_mode_idx = -1;
  for (const auto& p : paths) {
    if (p.sourceInfo.modeInfoIdx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
        p.sourceInfo.modeInfoIdx >= modes.size()) {
      continue;
    }
    if (modes[p.sourceInfo.modeInfoIdx].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) {
      continue;
    }
    if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
      vdd_src_mode_idx = static_cast<int>(p.sourceInfo.modeInfoIdx);
      break;
    }
  }
  if (vdd_src_mode_idx < 0) {
    return false;
  }
  if (req_w >= 320 && req_h >= 240) {
    modes[vdd_src_mode_idx].sourceMode.width = req_w;
    modes[vdd_src_mode_idx].sourceMode.height = req_h;
  }
  modes[vdd_src_mode_idx].sourceMode.position = target_pos;
  // Never persist temporary wireless-extend layouts into Windows' saved pure-physical CCD database.
  const UINT32 flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
  LONG rc = ::SetDisplayConfig(
      static_cast<UINT32>(paths.size()),
      paths.data(),
      static_cast<UINT32>(modes.size()),
      modes.data(),
      flags);
  mark_topology_changed_now();
  std::printf("[vdd] CCD extend position (%ux%u at %ld,%ld) rc=%ld\n",
              modes[vdd_src_mode_idx].sourceMode.width,
              modes[vdd_src_mode_idx].sourceMode.height,
              target_pos.x,
              target_pos.y,
              rc);
  std::fflush(stdout);
  return rc == ERROR_SUCCESS;
}

bool position_extend_virtual_monitor(
    const std::wstring& vdd_gdi,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    uint8_t placement,
    DesktopRect& out_rect) {
  if (vdd_gdi.empty()) return false;

  DEVMODEW best_dm{};
  bool found_exact = false;
  choose_best_display_mode_for_device(vdd_gdi.c_str(), req_w, req_h, req_fps, best_dm, found_exact);

  DEVMODEW cur_vdd{};
  cur_vdd.dmSize = sizeof(cur_vdd);
  bool cur_ok = ::EnumDisplaySettingsW(vdd_gdi.c_str(), ENUM_CURRENT_SETTINGS, &cur_vdd) != FALSE;
  DEVMODEW desired_dm = found_exact ? best_dm : cur_vdd;
  if (!found_exact && !cur_ok) {
    return false;
  }
  const uint32_t eff_w = desired_dm.dmPelsWidth > 0 ? desired_dm.dmPelsWidth : req_w;
  const uint32_t eff_h = desired_dm.dmPelsHeight > 0 ? desired_dm.dmPelsHeight : req_h;

  std::vector<DesktopRect> phys_rects;
  std::vector<std::wstring> phys_gdis;
  collect_active_physical_rects(phys_rects, &phys_gdis);
  POINTL target_pos{0, 0};
  compute_extend_display_position(phys_rects, eff_w, eff_h, placement, target_pos);

  desired_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL | DM_POSITION;
  desired_dm.dmPosition = target_pos;
  // Keep physical monitors anchored in place (staging primary first if needed) and move ParsecVDA atomically.
  for (size_t i = 0; i < phys_gdis.size(); ++i) {
    DEVMODEW pdm{};
    pdm.dmSize = sizeof(pdm);
    if (!::EnumDisplaySettingsW(phys_gdis[i].c_str(), ENUM_CURRENT_SETTINGS, &pdm)) continue;
    pdm.dmFields = DM_POSITION | DM_PELSWIDTH | DM_PELSHEIGHT;
    DWORD pflags = CDS_NORESET;
    if (phys_rects[i].left == 0 && phys_rects[i].top == 0) {
      pflags |= CDS_SET_PRIMARY;
    }
    ::ChangeDisplaySettingsExW(phys_gdis[i].c_str(), &pdm, nullptr, pflags, nullptr);
  }
  DWORD vdd_flags = CDS_NORESET | (phys_rects.empty() ? CDS_SET_PRIMARY : 0);
  LONG r1 = ::ChangeDisplaySettingsExW(vdd_gdi.c_str(), &desired_dm, nullptr, vdd_flags, nullptr);
  LONG r2 = (r1 == DISP_CHANGE_SUCCESSFUL)
                ? ::ChangeDisplaySettingsExW(nullptr, nullptr, nullptr, 0, nullptr)
                : r1;
  if (r2 != DISP_CHANGE_SUCCESSFUL) {
    std::fprintf(stderr, "[vdd] atomic extend position failed (rc=%ld), trying CCD fallback\n", r2);
    position_extend_via_ccd(eff_w, eff_h, target_pos);
  }

  for (int wait_idx = 0; wait_idx < 14; ++wait_idx) {
    DEVMODEW check_dm{};
    check_dm.dmSize = sizeof(check_dm);
    if (::EnumDisplaySettingsW(vdd_gdi.c_str(), ENUM_CURRENT_SETTINGS, &check_dm) &&
        check_dm.dmPelsWidth == eff_w &&
        check_dm.dmPelsHeight == eff_h &&
        check_dm.dmPosition.x == target_pos.x &&
        check_dm.dmPosition.y == target_pos.y) {
      break;
    }
    if (wait_idx == 4) {
      position_extend_via_ccd(eff_w, eff_h, target_pos);
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(35));
  }

  DEVMODEW final_dm{};
  final_dm.dmSize = sizeof(final_dm);
  if (!::EnumDisplaySettingsW(vdd_gdi.c_str(), ENUM_CURRENT_SETTINGS, &final_dm)) {
    return false;
  }
  out_rect.left = final_dm.dmPosition.x;
  out_rect.top = final_dm.dmPosition.y;
  out_rect.width = static_cast<int>(final_dm.dmPelsWidth);
  out_rect.height = static_cast<int>(final_dm.dmPelsHeight);
  return out_rect.width > 0 && out_rect.height > 0;
}

bool needs_clamp_to_work_area(const RECT& src, const RECT& work, bool has_active_monitor, bool curtain_mode = false) {
  LONG sw = src.right - src.left;
  LONG sh = src.bottom - src.top;
  if (sw <= 0 || sh <= 0) return false;
  if (src.left <= -20000 && src.top <= -20000) return false;
  if (!has_active_monitor) return true;

  LONG inter_l = std::max(src.left, work.left);
  LONG inter_t = std::max(src.top, work.top);
  LONG inter_r = std::min(src.right, work.right);
  LONG inter_b = std::min(src.bottom, work.bottom);
  LONG inter_w = std::max<LONG>(0, inter_r - inter_l);
  LONG inter_h = std::max<LONG>(0, inter_b - inter_t);

  LONG min_vis_w = std::min<LONG>(sw, 120);
  LONG min_vis_h = std::min<LONG>(sh, 80);
  if (inter_w < min_vis_w || inter_h < min_vis_h) return true;
  if (src.top < work.top - 24 || src.top > work.bottom - 48) return true;

  if (curtain_mode) {
    // In privacy screensaver mode physical displays remain active behind the curtain;
    // pull back any window whose center lies outside the virtual display work area or
    // that spills significantly (>48px overhang, <75% visible area) onto covered monitors.
    const LONG cx = src.left + sw / 2;
    const LONG cy = src.top + sh / 2;
    if (cx < work.left || cx >= work.right || cy < work.top || cy >= work.bottom) {
      return true;
    }
    const bool big_overhang =
        (src.left < work.left - 48) ||
        (src.right > work.right + 48) ||
        (src.bottom > work.bottom + 48);
    if (big_overhang) {
      const int64_t total_area = static_cast<int64_t>(sw) * static_cast<int64_t>(sh);
      const int64_t inter_area = static_cast<int64_t>(inter_w) * static_cast<int64_t>(inter_h);
      if (total_area > 0 && inter_area * 100 < total_area * 75) {
        return true;
      }
    }
  }
  return false;
}

RECT clamp_rect_to_work_area(const RECT& src, const RECT& work) {
  LONG work_w = std::max<LONG>(160, work.right - work.left);
  LONG work_h = std::max<LONG>(120, work.bottom - work.top);
  LONG sw = src.right - src.left;
  LONG sh = src.bottom - src.top;
  LONG nw = std::clamp<LONG>(sw, 120, work_w);
  LONG nh = std::clamp<LONG>(sh, 80, work_h);
  LONG max_x = work.right - nw;
  LONG max_y = work.bottom - nh;
  LONG nx = std::clamp<LONG>(src.left, work.left, std::max(work.left, max_x));
  LONG ny = std::clamp<LONG>(src.top, work.top, std::max(work.top, max_y));
  return RECT{nx, ny, nx + nw, ny + nh};
}

bool is_window_dwm_cloaked(HWND hwnd) {
  using DwmGetWindowAttributeFn = HRESULT(WINAPI*)(HWND, DWORD, PVOID, DWORD);
  static DwmGetWindowAttributeFn fn = []() -> DwmGetWindowAttributeFn {
    HMODULE mod = ::GetModuleHandleW(L"dwmapi.dll");
    if (!mod) mod = ::LoadLibraryW(L"dwmapi.dll");
    return mod ? reinterpret_cast<DwmGetWindowAttributeFn>(::GetProcAddress(mod, "DwmGetWindowAttribute")) : nullptr;
  }();
  if (!fn) return false;
  DWORD cloaked = 0;
  constexpr DWORD kDwmwaCloaked = 14;
  return SUCCEEDED(fn(hwnd, kDwmwaCloaked, &cloaked, sizeof(cloaked))) && cloaked != 0;
}

bool is_shell_window_class(const wchar_t* cls) {
  return _wcsicmp(cls, L"Shell_TrayWnd") == 0 ||
         _wcsicmp(cls, L"Shell_SecondaryTrayWnd") == 0 ||
         _wcsicmp(cls, L"Progman") == 0 ||
         _wcsicmp(cls, L"WorkerW") == 0 ||
         _wcsicmp(cls, L"NotifyIconOverflowWindow") == 0 ||
         _wcsicmp(cls, L"Windows.UI.Core.CoreWindow") == 0 ||
         _wcsicmp(cls, L"LdqPrivacyCurtainWnd") == 0 ||
         _wcsicmp(cls, L"LdqPrivacyCurtainCtrlWnd") == 0 ||
         _wcsicmp(cls, L"TaskListThumbnailWnd") == 0 ||
         _wcsicmp(cls, L"MultitaskingViewFrame") == 0 ||
         _wcsicmp(cls, L"ForegroundStaging") == 0 ||
         _wcsicmp(cls, L"Shell_LightDismissOverlay") == 0 ||
         _wcsicmp(cls, L"IME") == 0 ||
         _wcsicmp(cls, L"MSCTFIME UI") == 0;
}

bool query_primary_work_area(const std::wstring& preferred_gdi, RECT& out_work, HMONITOR* out_mon = nullptr) {
  if (out_mon) *out_mon = nullptr;
  if (!preferred_gdi.empty()) {
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (::EnumDisplaySettingsW(preferred_gdi.c_str(), ENUM_CURRENT_SETTINGS, &dm) &&
        dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0) {
      POINT pt{dm.dmPosition.x + static_cast<LONG>(dm.dmPelsWidth / 2),
               dm.dmPosition.y + static_cast<LONG>(dm.dmPelsHeight / 2)};
      HMONITOR hm = ::MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
      MONITORINFO mi{};
      mi.cbSize = sizeof(mi);
      if (hm && ::GetMonitorInfoW(hm, &mi)) {
        out_work = mi.rcWork;
        if (out_mon) *out_mon = hm;
        return (out_work.right - out_work.left) >= 320 && (out_work.bottom - out_work.top) >= 240;
      }
    }
  }
  if (::SystemParametersInfoW(SPI_GETWORKAREA, 0, &out_work, 0)) {
    if (out_mon) {
      POINT pt{(out_work.left + out_work.right) / 2, (out_work.top + out_work.bottom) / 2};
      *out_mon = ::MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
    }
    return (out_work.right - out_work.left) >= 320 && (out_work.bottom - out_work.top) >= 240;
  }
  return false;
}

struct WindowClampCtx {
  RECT work{};
  HMONITOR vdd_mon = nullptr;
  bool curtain_mode = false;
  size_t moved = 0;
};

BOOL CALLBACK clamp_desktop_window_proc(HWND hwnd, LPARAM lp) {
  auto* ctx = reinterpret_cast<WindowClampCtx*>(lp);
  if (!ctx || !::IsWindow(hwnd) || !::IsWindowVisible(hwnd)) {
    return TRUE;
  }
  LONG_PTR style = ::GetWindowLongPtrW(hwnd, GWL_STYLE);
  LONG_PTR ex_style = ::GetWindowLongPtrW(hwnd, GWL_EXSTYLE);
  if ((style & WS_CHILD) != 0) return TRUE;
  if (!ctx->curtain_mode) {
    if (::GetWindow(hwnd, GW_OWNER) != nullptr) return TRUE;
    if ((ex_style & (WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE)) != 0) return TRUE;
    if ((style & (WS_CAPTION | WS_THICKFRAME)) == 0) return TRUE;
  } else {
    // In privacy screensaver mode physical displays remain active, so pull owned popups,
    // frameless/borderless windows, and active tool windows back onto the virtual display too.
    if ((ex_style & WS_EX_NOACTIVATE) != 0 && (style & (WS_CAPTION | WS_THICKFRAME)) == 0) {
      return TRUE;
    }
    if ((ex_style & WS_EX_TOOLWINDOW) != 0 && (ex_style & WS_EX_NOACTIVATE) != 0) {
      return TRUE;
    }
  }
  if (is_window_dwm_cloaked(hwnd)) return TRUE;
  if (::IsHungAppWindow(hwnd)) return TRUE;

  wchar_t cls[96]{};
  if (::GetClassNameW(hwnd, cls, 96) > 0 && is_shell_window_class(cls)) {
    return TRUE;
  }

  WINDOWPLACEMENT wp{};
  wp.length = sizeof(wp);
  if (!::GetWindowPlacement(hwnd, &wp)) {
    return TRUE;
  }

  const LONG min_w = ctx->curtain_mode ? 120 : 160;
  const LONG min_h = ctx->curtain_mode ? 80 : 100;
  LONG norm_w = wp.rcNormalPosition.right - wp.rcNormalPosition.left;
  LONG norm_h = wp.rcNormalPosition.bottom - wp.rcNormalPosition.top;
  HMONITOR norm_mon = (norm_w > 0 && norm_h > 0)
                          ? ::MonitorFromRect(&wp.rcNormalPosition, MONITOR_DEFAULTTONULL)
                          : nullptr;
  const bool norm_on_other_mon =
      ctx->curtain_mode && ctx->vdd_mon &&
      (wp.showCmd == SW_SHOWMINIMIZED || wp.showCmd == SW_SHOWMAXIMIZED) &&
      norm_w > 0 && norm_h > 0 &&
      (norm_mon == nullptr || norm_mon != ctx->vdd_mon);
  if ((norm_w >= min_w && norm_h >= min_h) || norm_on_other_mon) {
    bool norm_has_mon = (norm_mon != nullptr);
    if (norm_on_other_mon || needs_clamp_to_work_area(wp.rcNormalPosition, ctx->work, norm_has_mon, ctx->curtain_mode)) {
      RECT orig = wp.rcNormalPosition;
      RECT next = clamp_rect_to_work_area(orig, ctx->work);
      if (next.left != orig.left || next.top != orig.top ||
          next.right != orig.right || next.bottom != orig.bottom) {
        wp.rcNormalPosition = next;
        if (::SetWindowPlacement(hwnd, &wp)) {
          ++ctx->moved;
          std::printf("[vdd] clamped off-screen window 0x%p (%ls) (%ld,%ld)-(%ld,%ld) -> (%ld,%ld)-(%ld,%ld)\n",
                      static_cast<void*>(hwnd), cls,
                      orig.left, orig.top, orig.right, orig.bottom,
                      next.left, next.top, next.right, next.bottom);
          std::fflush(stdout);
        }
      }
    }
  }

  if (wp.showCmd == SW_SHOWMAXIMIZED) {
    if (ctx->curtain_mode && ctx->vdd_mon) {
      HMONITOR cur_mon = ::MonitorFromWindow(hwnd, MONITOR_DEFAULTTONEAREST);
      if (cur_mon && cur_mon != ctx->vdd_mon) {
        RECT next = clamp_rect_to_work_area(wp.rcNormalPosition, ctx->work);
        WINDOWPLACEMENT restore_wp = wp;
        restore_wp.flags = WPF_ASYNCWINDOWPLACEMENT;
        restore_wp.showCmd = SW_SHOWNOACTIVATE;
        restore_wp.rcNormalPosition = next;
        if (::SetWindowPlacement(hwnd, &restore_wp)) {
          const LONG nw = next.right - next.left;
          const LONG nh = next.bottom - next.top;
          ::SetWindowPos(
              hwnd,
              nullptr,
              next.left,
              next.top,
              nw,
              nh,
              SWP_NOZORDER | SWP_NOACTIVATE | SWP_ASYNCWINDOWPOS);
          ::ShowWindowAsync(hwnd, SW_SHOWMAXIMIZED);
          ++ctx->moved;
          std::printf("[vdd] relocated maximized window 0x%p (%ls) onto virtual display\n",
                      static_cast<void*>(hwnd), cls);
          std::fflush(stdout);
        }
      }
    }
    return TRUE;
  }

  if (wp.showCmd != SW_SHOWMINIMIZED) {
    RECT cur{};
    if (::GetWindowRect(hwnd, &cur)) {
      LONG cw = cur.right - cur.left;
      LONG ch = cur.bottom - cur.top;
      if (cw >= min_w && ch >= min_h) {
        HMONITOR cur_mon = ::MonitorFromRect(&cur, MONITOR_DEFAULTTONULL);
        bool cur_has_mon = (cur_mon != nullptr);
        bool on_other_mon = ctx->curtain_mode && ctx->vdd_mon && cur_mon && cur_mon != ctx->vdd_mon;
        if (on_other_mon || needs_clamp_to_work_area(cur, ctx->work, cur_has_mon, ctx->curtain_mode)) {
          RECT next = clamp_rect_to_work_area(cur, ctx->work);
          if (::SetWindowPos(
                  hwnd,
                  nullptr,
                  next.left,
                  next.top,
                  next.right - next.left,
                  next.bottom - next.top,
                  SWP_NOZORDER | SWP_NOACTIVATE | SWP_ASYNCWINDOWPOS)) {
            ++ctx->moved;
          }
        }
      }
    }
  }
  return TRUE;
}

}  // namespace

bool VirtualDisplayManager::set_virtual_monitor_mode(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    bool set_primary,
    DesktopRect& out_rect) {
  if (vdd_gdi_device_.empty()) return false;
  sync_to_active_desktop();

  DEVMODEW best_dm{};
  bool found_exact_res = false;
  choose_best_display_mode_for_device(vdd_gdi_device_.c_str(), req_w, req_h, req_fps, best_dm, found_exact_res);

  DEVMODEW cur{};
  cur.dmSize = sizeof(cur);
  bool cur_ok = ::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &cur) != FALSE;

  DEVMODEW desired_dm = found_exact_res ? best_dm : cur;
  if (!found_exact_res && !cur_ok) {
    return false;
  }
  if (!found_exact_res) {
    std::fprintf(stderr, "[vdd] requested %ux%u@%uHz not enumerated on %ls, keeping active mode %lux%lu\n",
                 req_w, req_h, req_fps, vdd_gdi_device_.c_str(), cur.dmPelsWidth, cur.dmPelsHeight);
  }

  int hz_diff = cur_ok
                    ? std::abs(static_cast<int>(cur.dmDisplayFrequency) - static_cast<int>(desired_dm.dmDisplayFrequency))
                    : 1000;
  bool mode_diff = !cur_ok ||
                   cur.dmPelsWidth != desired_dm.dmPelsWidth ||
                   cur.dmPelsHeight != desired_dm.dmPelsHeight ||
                   hz_diff > 5;
  bool pos_diff = set_primary && (!cur_ok || cur.dmPosition.x != 0 || cur.dmPosition.y != 0);
  bool res_pos_match = cur_ok &&
                       cur.dmPelsWidth == desired_dm.dmPelsWidth &&
                       cur.dmPelsHeight == desired_dm.dmPelsHeight &&
                       !pos_diff;
  if (mode_diff || pos_diff) {
    size_t ap = 0, av = 0;
    query_active_display_counts(ap, av);
    std::printf("[vdd] mode_adjust cur_ok=%d cur=%lux%lu@%lu pos=(%ld,%ld) want=%lux%lu@%lu ap=%zu av=%zu\n",
                cur_ok ? 1 : 0,
                cur_ok ? cur.dmPelsWidth : 0UL,
                cur_ok ? cur.dmPelsHeight : 0UL,
                cur_ok ? cur.dmDisplayFrequency : 0UL,
                cur_ok ? cur.dmPosition.x : -1L,
                cur_ok ? cur.dmPosition.y : -1L,
                desired_dm.dmPelsWidth,
                desired_dm.dmPelsHeight,
                desired_dm.dmDisplayFrequency,
                ap,
                av);
    std::fflush(stdout);
    bool cds_ok = false;
    bool hz_only_rejected = false;
    bool used_ccd_promote = false;
    if (res_pos_match) {
      // Only refresh rate differs while resolution and (0,0) primary already match.
      // Try a plain single-display GDI refresh-rate change; never fall back to CCD primary
      // promote here because CCD leaves vRefresh unchanged and causes repeated multi-monitor stalls.
      DEVMODEW hz_dm = desired_dm;
      hz_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
      LONG rc_hz = ::ChangeDisplaySettingsExW(vdd_gdi_device_.c_str(), &hz_dm, nullptr, 0, nullptr);
      cds_ok = (rc_hz == DISP_CHANGE_SUCCESSFUL);
      if (!cds_ok) {
        hz_only_rejected = true;
        rejected_hz_w_ = cur.dmPelsWidth;
        rejected_hz_h_ = cur.dmPelsHeight;
        rejected_hz_cur_ = cur.dmDisplayFrequency;
        rejected_hz_req_ = req_fps;
        std::printf("[vdd] refresh-only switch skipped (%lux%lu@%lu -> %uHz rc=%ld); keeping active primary mode\n",
                    cur.dmPelsWidth, cur.dmPelsHeight, cur.dmDisplayFrequency, req_fps, rc_hz);
        std::fflush(stdout);
      } else {
        rejected_hz_w_ = rejected_hz_h_ = rejected_hz_cur_ = rejected_hz_req_ = 0;
      }
    } else if (set_primary && (ap > 0 || av > 1)) {
      cds_ok = make_vdd_primary_atomic(vdd_gdi_device_, desired_dm);
    } else {
      desired_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
      DWORD cds_flags = 0;
      if (set_primary) {
        desired_dm.dmFields |= DM_POSITION;
        desired_dm.dmPosition = {0, 0};
        cds_flags |= CDS_SET_PRIMARY;
      }
      // Apply transient virtual display mode directly without writing CDS_UPDATEREGISTRY
      // so Windows never reloads saved physical multi-monitor registry state.
      cds_ok = (::ChangeDisplaySettingsExW(vdd_gdi_device_.c_str(), &desired_dm, nullptr, cds_flags, nullptr) ==
                DISP_CHANGE_SUCCESSFUL);
    }
    if (!cds_ok && !hz_only_rejected && set_primary) {
      // Winlogon or IddCx v2 often rejects GDI ChangeDisplaySettingsExW (rc=-4 DISP_CHANGE_NOTUPDATED);
      // fall back to CCD SetDisplayConfig so ParsecVDA still promotes to (0,0) primary safely.
      // Never pass privacy=true in screensaver curtain mode, or CCD will unplug/turn off physical monitors.
      const bool topo_blackout = privacy_active_ && !privacy_curtain_active_;
      used_ccd_promote = promote_vdd_primary_via_ccd(desired_dm.dmPelsWidth, desired_dm.dmPelsHeight, topo_blackout);
      if (!used_ccd_promote && topo_blackout) {
        used_ccd_promote = promote_vdd_primary_via_ccd(desired_dm.dmPelsWidth, desired_dm.dmPelsHeight, false);
      }
    }
    if (!res_pos_match && (cds_ok || used_ccd_promote)) {
      rejected_hz_w_ = rejected_hz_h_ = rejected_hz_cur_ = rejected_hz_req_ = 0;
    }

    if (!hz_only_rejected) {
      for (int wait_idx = 0; wait_idx < 20; ++wait_idx) {
        if (wait_idx > 0) {
          std::this_thread::sleep_for(std::chrono::milliseconds(35));
        }
        std::vector<DISPLAYCONFIG_PATH_INFO> active_paths;
        std::vector<DISPLAYCONFIG_MODE_INFO> active_modes;
        if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, active_paths, active_modes)) {
          for (const auto& p : active_paths) {
            if (is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id)) {
              std::wstring refreshed = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
              if (!refreshed.empty()) {
                vdd_gdi_device_ = refreshed;
              }
              break;
            }
          }
        }
        DEVMODEW probe_cur{};
        probe_cur.dmSize = sizeof(probe_cur);
        if (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &probe_cur) &&
            probe_cur.dmPelsWidth == desired_dm.dmPelsWidth &&
            probe_cur.dmPelsHeight == desired_dm.dmPelsHeight &&
            (!set_primary || (probe_cur.dmPosition.x == 0 && probe_cur.dmPosition.y == 0))) {
          break;
        }
      }
    }

    DEVMODEW final_dm{};
    final_dm.dmSize = sizeof(final_dm);
    if (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &final_dm)) {
      out_rect.left = final_dm.dmPosition.x;
      out_rect.top = final_dm.dmPosition.y;
      out_rect.width = static_cast<int>(final_dm.dmPelsWidth);
      out_rect.height = static_cast<int>(final_dm.dmPelsHeight);
      if (cds_ok && !used_ccd_promote && !hz_only_rejected &&
          final_dm.dmPelsWidth == desired_dm.dmPelsWidth &&
          final_dm.dmPelsHeight == desired_dm.dmPelsHeight) {
        // Sync the newly applied GDI mode into Windows' CCD database; skip when CCD promote already saved it.
        (void)persist_active_ccd_mode_to_db(vdd_gdi_device_, final_dm.dmPelsWidth, final_dm.dmPelsHeight);
      }
      return out_rect.width > 0 && out_rect.height > 0;
    }
    return false;
  }

  DEVMODEW final_dm{};
  final_dm.dmSize = sizeof(final_dm);
  if (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &final_dm)) {
    out_rect.left = final_dm.dmPosition.x;
    out_rect.top = final_dm.dmPosition.y;
    out_rect.width = static_cast<int>(final_dm.dmPelsWidth);
    out_rect.height = static_cast<int>(final_dm.dmPelsHeight);
    return out_rect.width > 0 && out_rect.height > 0;
  }
  return false;
}

bool VirtualDisplayManager::activate(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    bool privacy_mode,
    std::wstring& out_gdi_device,
    DesktopRect& out_rect,
    bool extend_mode,
    uint8_t extend_placement) {
  if (extend_mode) {
    privacy_mode = false;
  }
  if (!ensure_driver_ready_with_recovery()) {
    std::fprintf(stderr, "[vdd] Parsec Virtual Display Adapter not installed or not ready\n");
    return false;
  }

  if (is_open_cooldown_active()) {
    std::fprintf(stderr, "[vdd] Parsec Virtual Display Adapter open cooldown active; using physical display\n");
    return false;
  }

  // Prefer the persistent out-of-process keeper so updates, crashes, and session switches never
  // unplug ParsecVDA or expose an unlocked desktop on physical monitors. Retry once if we race
  // against an idle-exiting keeper closing its pipe.
  bool k_reused_active = false;
  for (int k_try = 0; k_try < 2 && !keeper_backed_; ++k_try) {
    if (!keeper_.ensure_connected(true)) {
      break;
    }
    KeeperStatus kst{};
    if (keeper_.claim(kst)) {
      if (kst.active && kst.index >= 0) {
        if (backup_paths_.empty()) {
          (void)read_backup_file(backup_paths_, backup_modes_);
        }
        int k_idx = -1;
        bool k_reused = false;
        if (keeper_.ensure_vdd(k_idx, k_reused) && k_idx >= 0) {
          keeper_backed_ = true;
          vdd_index_ = k_idx;
          k_reused_active = k_reused;
          DISPLAYCONFIG_PATH_INFO kp{};
          std::wstring kgdi;
          if (k_reused && find_vdd_target_path(kp, kgdi) && !kgdi.empty()) {
            vdd_gdi_device_ = kgdi;
            topology_modified_ = true;
            privacy_active_ = kst.privacy;
            privacy_curtain_active_ = kst.curtain;
            extend_active_ = kst.extend;
            std::printf("[vdd] adopted active virtual display from keeper (index=%d dev=%ls privacy=%d curtain=%d extend=%d)\n",
                        vdd_index_, vdd_gdi_device_.c_str(),
                        privacy_active_ ? 1 : 0, privacy_curtain_active_ ? 1 : 0, extend_active_ ? 1 : 0);
            std::fflush(stdout);
            return reconfigure(req_w, req_h, req_fps, privacy_mode, out_gdi_device, out_rect, extend_mode, extend_placement);
          }
          std::printf("[vdd] attached keeper virtual display index=%d (reused=%d)\n", vdd_index_, k_reused ? 1 : 0);
          std::fflush(stdout);
          break;
        }
        keeper_.disconnect();
      } else {
        wait_topology_cooldown(1200);
        ensure_custom_vdd_slot_for_mode(req_w, req_h, req_fps);
        if (backup_paths_.empty()) {
          snapshot_physical_topology();
        }
        int k_idx = -1;
        bool k_reused = false;
        if (keeper_.ensure_vdd(k_idx, k_reused) && k_idx >= 0) {
          keeper_backed_ = true;
          vdd_index_ = k_idx;
          k_reused_active = k_reused;
          std::printf("[vdd] added virtual display index=%d via keeper (reused=%d)\n", vdd_index_, k_reused ? 1 : 0);
          std::fflush(stdout);
          if (!k_reused) {
            mark_topology_changed_now();
            std::this_thread::sleep_for(std::chrono::milliseconds(450));
          }
          break;
        }
        keeper_.disconnect();
      }
    } else {
      keeper_.disconnect();
    }
    if (k_try == 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(120));
    }
  }

  if (!keeper_backed_) {
    // Prevent rapid DP audio (nvhda64v.sys) / UMDF IddCx PnP unload/reload storms after a physical restore.
    wait_topology_cooldown(1200);
    ensure_custom_vdd_slot_for_mode(req_w, req_h, req_fps);

    if (!open_and_start_keepalive()) {
      return false;
    }

    if (backup_paths_.empty()) {
      snapshot_physical_topology();
    }

    if (vdd_index_ < 0) {
      vdd_index_ = add_vdd_display_with_retry(static_cast<HANDLE>(vdd_handle_), ioctl_mu_, "activate");
      if (vdd_index_ < 0) {
        delete_backup_file();
        backup_paths_.clear();
        backup_modes_.clear();
        stop_keepalive_and_close();
        return false;
      }
      std::printf("[vdd] added virtual display index=%d\n", vdd_index_);
      mark_topology_changed_now();
      // Let Windows PnP/WDDM initialize the virtual monitor modes before applying CCD topology.
      std::this_thread::sleep_for(std::chrono::milliseconds(450));
    }
  }
  (void)k_reused_active;

  const bool want_curtain = privacy_mode && !extend_mode && keeper_backed_ && is_privacy_screensaver_configured();
  const bool topo_blackout = privacy_mode && !want_curtain;
  if (!apply_topology(topo_blackout, req_w, req_h)) {
    deactivate();
    return false;
  }

  if (extend_mode) {
    if (!position_extend_virtual_monitor(vdd_gdi_device_, req_w, req_h, req_fps, extend_placement, out_rect)) {
      deactivate();
      return false;
    }
    out_gdi_device = vdd_gdi_device_;
    size_t active_phys = 0, active_vdd = 0;
    query_active_display_counts(active_phys, active_vdd);
    if (active_vdd == 0 || out_rect.width <= 0 || out_rect.height <= 0 ||
        (active_phys > 0 && out_rect.left == 0 && out_rect.top == 0)) {
      std::fprintf(stderr,
                   "[vdd] extend verification failed (phys=%zu vdd=%zu pos=%d,%d %dx%d), reverting\n",
                   active_phys, active_vdd, out_rect.left, out_rect.top, out_rect.width, out_rect.height);
      deactivate();
      return false;
    }
    extend_active_ = true;
    extend_placement_ = extend_placement;
    privacy_active_ = false;
    privacy_curtain_active_ = false;
    ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
    std::printf("[vdd] extend virtual display active dev=%ls rect=%dx%d pos=(%d,%d) placement=%u (active_vdd=%zu active_physical=%zu)\n",
                out_gdi_device.c_str(), out_rect.width, out_rect.height, out_rect.left, out_rect.top,
                static_cast<unsigned>(extend_placement), active_vdd, active_phys);
    return true;
  }

  extend_active_ = false;
  extend_placement_ = 0;
  // Stage privacy/curtain flags before set_virtual_monitor_mode so any CCD primary fallback respects curtain mode.
  const bool prev_privacy_active = privacy_active_;
  const bool prev_curtain_active = privacy_curtain_active_;
  privacy_active_ = privacy_mode;
  privacy_curtain_active_ = want_curtain;
  if (!set_virtual_monitor_mode(req_w, req_h, req_fps, true, out_rect)) {
    privacy_active_ = prev_privacy_active;
    privacy_curtain_active_ = prev_curtain_active;
    deactivate();
    return false;
  }
  out_gdi_device = vdd_gdi_device_;

  size_t active_phys = 0, active_vdd = 0;
  query_active_display_counts(active_phys, active_vdd);
  const bool on_default_desktop = is_default_desktop_active();
  const bool need_primary_fix = (out_rect.left != 0 || out_rect.top != 0);
  const bool need_privacy_fix = (topo_blackout && active_phys > 0);
  if (need_primary_fix || need_privacy_fix) {
    if (promote_vdd_primary_via_ccd(req_w, req_h, topo_blackout) ||
        (need_primary_fix && topo_blackout && promote_vdd_primary_via_ccd(req_w, req_h, false))) {
      std::this_thread::sleep_for(std::chrono::milliseconds(120));
      DEVMODEW refreshed{};
      refreshed.dmSize = sizeof(refreshed);
      if (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &refreshed)) {
        out_rect.left = refreshed.dmPosition.x;
        out_rect.top = refreshed.dmPosition.y;
        out_rect.width = static_cast<int>(refreshed.dmPelsWidth);
        out_rect.height = static_cast<int>(refreshed.dmPelsHeight);
      }
      query_active_display_counts(active_phys, active_vdd);
    }
  }

  // On Winlogon lock screen, Windows may ignore privacy-disabling physical monitors until Default desktop
  // resumes; keep ParsecVDA active if it cleanly holds (0,0) primary so we avoid rapid unplug crashes and
  // immediately deliver the requested horizontal resolution (privacy re-enforces right after unlock).
  bool privacy_fatal = on_default_desktop && topo_blackout && active_phys > 0;
  if (privacy_fatal || out_rect.left != 0 || out_rect.top != 0) {
    std::fprintf(stderr,
                 "[vdd] verification failed after activate (default=%d privacy=%d curtain=%d active_phys=%zu pos=%d,%d %dx%d), reverting\n",
                 on_default_desktop ? 1 : 0, privacy_mode ? 1 : 0, want_curtain ? 1 : 0, active_phys,
                 out_rect.left, out_rect.top, out_rect.width, out_rect.height);
    deactivate();
    return false;
  }

  privacy_active_ = privacy_mode;
  privacy_curtain_active_ = want_curtain;
  ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
  if (on_default_desktop && privacy_mode && (want_curtain || active_phys == 0)) {
    clamp_offscreen_windows_if_privacy();
  }
  std::printf("[vdd] virtual display active dev=%ls rect=%dx%d pos=(%d,%d) privacy=%d curtain=%d (active_vdd=%zu active_physical=%zu default=%d)\n",
              out_gdi_device.c_str(), out_rect.width, out_rect.height, out_rect.left, out_rect.top,
              privacy_mode ? 1 : 0, want_curtain ? 1 : 0, active_vdd, active_phys, on_default_desktop ? 1 : 0);
  return true;
}

bool VirtualDisplayManager::reconfigure(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    bool privacy_mode,
    std::wstring& out_gdi_device,
    DesktopRect& out_rect,
    bool extend_mode,
    uint8_t extend_placement) {
  if (extend_mode) {
    privacy_mode = false;
  }
  if (!is_active()) {
    return activate(req_w, req_h, req_fps, privacy_mode, out_gdi_device, out_rect, extend_mode, extend_placement);
  }
  ensure_custom_vdd_slot_for_mode(req_w, req_h, req_fps);
  if (backup_paths_.empty()) {
    snapshot_physical_topology();
  }

  const bool want_curtain = privacy_mode && !extend_mode && keeper_backed_ && is_privacy_screensaver_configured();
  const bool topo_blackout = privacy_mode && !want_curtain;
  // Fast no-op path: if the active ParsecVDA monitor already satisfies mode, placement/primary, and privacy state,
  // reuse it directly without invoking CCD/IOCTL changes that stress WUDFHost during quick reconnects.
  if (!vdd_gdi_device_.empty()) {
    DEVMODEW cur_dm{};
    cur_dm.dmSize = sizeof(cur_dm);
    if (::EnumDisplaySettingsW(vdd_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &cur_dm) &&
        cur_dm.dmPelsWidth == req_w &&
        cur_dm.dmPelsHeight == req_h &&
        (std::abs(static_cast<int>(cur_dm.dmDisplayFrequency) - static_cast<int>(req_fps)) <= 5 ||
         (rejected_hz_w_ == req_w && rejected_hz_h_ == req_h &&
          rejected_hz_cur_ == cur_dm.dmDisplayFrequency && rejected_hz_req_ == req_fps))) {
      bool pos_ok = false;
      if (extend_mode) {
        std::vector<DesktopRect> phys_rects;
        collect_active_physical_rects(phys_rects);
        POINTL want_pos{0, 0};
        compute_extend_display_position(phys_rects, req_w, req_h, extend_placement, want_pos);
        pos_ok = (extend_active_ && extend_placement_ == extend_placement &&
                  cur_dm.dmPosition.x == want_pos.x && cur_dm.dmPosition.y == want_pos.y);
      } else {
        pos_ok = (!extend_active_ && cur_dm.dmPosition.x == 0 && cur_dm.dmPosition.y == 0);
      }
      if (pos_ok) {
        size_t ap_now = 0, av_now = 0;
        query_active_display_counts(ap_now, av_now);
        const bool on_def = is_default_desktop_active();
        const bool priv_ok =
            (privacy_mode == privacy_active_) &&
            (want_curtain == privacy_curtain_active_) &&
            (!on_def || !topo_blackout || ap_now == 0) &&
            (!on_def || !want_curtain || ap_now > 0 || backup_paths_.empty());
        if (av_now >= 1 && priv_ok) {
          out_gdi_device = vdd_gdi_device_;
          out_rect = DesktopRect{
              cur_dm.dmPosition.x,
              cur_dm.dmPosition.y,
              static_cast<int>(cur_dm.dmPelsWidth),
              static_cast<int>(cur_dm.dmPelsHeight),
          };
          if (on_def && privacy_mode && (want_curtain || ap_now == 0)) {
            clamp_offscreen_windows_if_privacy();
          }
          std::printf("[vdd] virtual display reused directly dev=%ls rect=%dx%d pos=(%d,%d) privacy=%d curtain=%d extend=%d\n",
                      out_gdi_device.c_str(), out_rect.width, out_rect.height,
                      out_rect.left, out_rect.top, privacy_mode ? 1 : 0, want_curtain ? 1 : 0, extend_mode ? 1 : 0);
          std::fflush(stdout);
          return true;
        }
      }
    }
  }

  DISPLAYCONFIG_PATH_INFO probe_path{};
  std::wstring probe_gdi;
  bool force_reapply = false;
  bool replugged = false;
  bool target_present = false;
  for (int probe_try = 0; probe_try < 3; ++probe_try) {
    if (query_all_paths_vdd_info(vdd_index_, probe_path, probe_gdi, true) ||
        query_all_paths_vdd_info(vdd_index_, probe_path, probe_gdi, false)) {
      target_present = true;
      break;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
  }
  const std::wstring enum_gdi = !vdd_gdi_device_.empty() ? vdd_gdi_device_ : probe_gdi;
  bool enum_exact_res = false;
  if (target_present && !enum_gdi.empty()) {
    DEVMODEW enum_dm{};
    choose_best_display_mode_for_device(enum_gdi.c_str(), req_w, req_h, req_fps, enum_dm, enum_exact_res);
  }
  const bool need_pre_replug =
      !target_present ||
      (!enum_gdi.empty() && should_replug_vdd_for_mode_change(target_present, enum_exact_res, is_driver_ready()));
  if (need_pre_replug) {
    if (!is_driver_ready()) {
      std::fprintf(stderr, "[vdd] ParsecVDA unavailable during reconfigure; skipping replug to avoid UMDF crash\n");
      return false;
    }
    std::printf("[vdd] %s (%ux%u@%u), re-plugging virtual display...\n",
                !target_present ? "ParsecVDA target missing during reconfigure"
                                : "ParsecVDA custom mode not enumerated yet",
                req_w, req_h, req_fps);
    std::fflush(stdout);
    if (!replug_vdd_monitor()) {
      return false;
    }
    force_reapply = true;
    replugged = true;
  }

  size_t cur_phys = 0, cur_vdd = 0;
  query_active_display_counts(cur_phys, cur_vdd);
  bool need_privacy_enforce = topo_blackout && (cur_phys > 0 || !privacy_active_ || privacy_curtain_active_);
  bool need_restore_phys_for_extend = extend_mode && (cur_phys == 0 && !backup_paths_.empty());
  bool need_restore_phys_for_curtain = want_curtain && (cur_phys == 0 && !backup_paths_.empty());
  if (force_reapply || cur_vdd == 0 || privacy_mode != privacy_active_ || want_curtain != privacy_curtain_active_ ||
      need_privacy_enforce || need_restore_phys_for_extend || need_restore_phys_for_curtain) {
    if (!replugged) {
      wait_topology_cooldown(1500);
    }
    if (!apply_topology(topo_blackout, req_w, req_h)) {
      if (!force_reapply && replug_vdd_monitor()) {
        replugged = true;
        if (!apply_topology(topo_blackout, req_w, req_h)) {
          return false;
        }
      } else {
        return false;
      }
    }
  }
  if (!replugged && !vdd_gdi_device_.empty() && enum_gdi.empty()) {
    DEVMODEW post_dm{};
    bool post_exact = false;
    choose_best_display_mode_for_device(vdd_gdi_device_.c_str(), req_w, req_h, req_fps, post_dm, post_exact);
    if (should_replug_vdd_for_mode_change(true, post_exact, is_driver_ready())) {
      std::printf("[vdd] ParsecVDA activated without %ux%u@%u; re-plugging virtual display...\n",
                  req_w, req_h, req_fps);
      std::fflush(stdout);
      if (!replug_vdd_monitor()) {
        return false;
      }
      if (!apply_topology(topo_blackout, req_w, req_h)) {
        return false;
      }
    }
  }
  if (extend_mode) {
    if (!position_extend_virtual_monitor(vdd_gdi_device_, req_w, req_h, req_fps, extend_placement, out_rect)) {
      return false;
    }
    out_gdi_device = vdd_gdi_device_;
    size_t active_phys = 0, active_vdd = 0;
    query_active_display_counts(active_phys, active_vdd);
    if (active_vdd == 0 || out_rect.width <= 0 || out_rect.height <= 0 ||
        (active_phys > 0 && out_rect.left == 0 && out_rect.top == 0)) {
      std::fprintf(stderr,
                   "[vdd] extend reconfigure verification failed (phys=%zu vdd=%zu pos=%d,%d)\n",
                   active_phys, active_vdd, out_rect.left, out_rect.top);
      return false;
    }
    extend_active_ = true;
    extend_placement_ = extend_placement;
    privacy_active_ = false;
    privacy_curtain_active_ = false;
    std::printf("[vdd] extend virtual display updated dev=%ls rect=%dx%d pos=(%d,%d) placement=%u (active_vdd=%zu active_physical=%zu)\n",
                out_gdi_device.c_str(), out_rect.width, out_rect.height, out_rect.left, out_rect.top,
                static_cast<unsigned>(extend_placement), active_vdd, active_phys);
    return true;
  }

  extend_active_ = false;
  extend_placement_ = 0;
  // Stage privacy/curtain flags before set_virtual_monitor_mode so any CCD primary fallback respects curtain mode.
  const bool prev_privacy_active = privacy_active_;
  const bool prev_curtain_active = privacy_curtain_active_;
  privacy_active_ = privacy_mode;
  privacy_curtain_active_ = want_curtain;
  if (!set_virtual_monitor_mode(req_w, req_h, req_fps, true, out_rect)) {
    privacy_active_ = prev_privacy_active;
    privacy_curtain_active_ = prev_curtain_active;
    return false;
  }
  out_gdi_device = vdd_gdi_device_;
  size_t active_phys = 0, active_vdd = 0;
  query_active_display_counts(active_phys, active_vdd);
  const bool on_default_desktop = is_default_desktop_active();
  if ((on_default_desktop && topo_blackout && active_phys > 0) || out_rect.left != 0 || out_rect.top != 0) {
    std::fprintf(stderr,
                 "[vdd] reconfigure verification failed (privacy=%d curtain=%d active_phys=%zu pos=%d,%d)\n",
                 privacy_mode ? 1 : 0, want_curtain ? 1 : 0, active_phys, out_rect.left, out_rect.top);
    return false;
  }
  privacy_active_ = privacy_mode;
  privacy_curtain_active_ = want_curtain;
  if (on_default_desktop && privacy_mode && (want_curtain || active_phys == 0)) {
    clamp_offscreen_windows_if_privacy();
  }
  std::printf("[vdd] virtual display reused dev=%ls rect=%dx%d pos=(%d,%d) privacy=%d curtain=%d (active_vdd=%zu active_physical=%zu)\n",
              out_gdi_device.c_str(), out_rect.width, out_rect.height, out_rect.left, out_rect.top,
              privacy_mode ? 1 : 0, want_curtain ? 1 : 0, active_vdd, active_phys);
  return true;
}

namespace {

bool find_fallback_active_display(std::wstring& out_gdi, bool& out_is_mtt_vdd) {
  out_gdi.clear();
  out_is_mtt_vdd = false;
  sync_to_active_desktop();

  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) && !paths.empty()) {
    std::wstring primary_gdi;
    std::wstring any_gdi;
    for (const auto& p : paths) {
      std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
      if (gdi.empty()) continue;
      bool is_mtt = false;
      if (is_mtt_or_generic_virtual_target(p.targetInfo.adapterId, p.targetInfo.id, &is_mtt)) {
        out_gdi = gdi;
        out_is_mtt_vdd = is_mtt || is_gdi_device_mtt_vdd(gdi);
        return true;
      }
      if (is_gdi_device_mtt_vdd(gdi)) {
        out_gdi = gdi;
        out_is_mtt_vdd = true;
        return true;
      }
      POINTL pos{};
      if (primary_gdi.empty() && find_source_mode_position(p, modes, pos) && pos.x == 0 && pos.y == 0) {
        primary_gdi = gdi;
      }
      if (any_gdi.empty()) {
        any_gdi = gdi;
      }
    }
    if (!primary_gdi.empty()) {
      out_gdi = primary_gdi;
      out_is_mtt_vdd = is_gdi_device_mtt_vdd(primary_gdi);
      return true;
    }
    if (!any_gdi.empty()) {
      out_gdi = any_gdi;
      out_is_mtt_vdd = is_gdi_device_mtt_vdd(any_gdi);
      return true;
    }
  }

  DISPLAY_DEVICEW dd{};
  dd.cb = sizeof(dd);
  std::wstring any_dev;
  for (DWORD idx = 0; ::EnumDisplayDevicesW(nullptr, idx, &dd, 0); ++idx) {
    if ((dd.StateFlags & DISPLAY_DEVICE_ATTACHED_TO_DESKTOP) != 0) {
      if ((dd.StateFlags & DISPLAY_DEVICE_PRIMARY_DEVICE) != 0) {
        out_gdi = dd.DeviceName;
        out_is_mtt_vdd = is_gdi_device_mtt_vdd(out_gdi);
        return true;
      }
      if (any_dev.empty()) {
        any_dev = dd.DeviceName;
      }
    }
    dd = {};
    dd.cb = sizeof(dd);
  }
  if (!any_dev.empty()) {
    out_gdi = any_dev;
    out_is_mtt_vdd = is_gdi_device_mtt_vdd(out_gdi);
    return true;
  }
  return false;
}

bool apply_fallback_mode_via_ccd(const std::wstring& gdi_dev, uint32_t req_w, uint32_t req_h) {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }
  bool touched = false;
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (_wcsicmp(gdi.c_str(), gdi_dev.c_str()) != 0) continue;
    const UINT32 idx = p.sourceInfo.modeInfoIdx;
    if (idx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID || idx >= modes.size()) continue;
    if (modes[idx].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) continue;
    modes[idx].sourceMode.width = req_w;
    modes[idx].sourceMode.height = req_h;
    touched = true;
    break;
  }
  if (!touched) return false;
  LONG rc = ::SetDisplayConfig(
      static_cast<UINT32>(paths.size()),
      paths.data(),
      static_cast<UINT32>(modes.size()),
      modes.data(),
      SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES);
  std::printf("[vdd] fallback CCD mode (%ux%u on %ls) rc=%ld\n", req_w, req_h, gdi_dev.c_str(), rc);
  std::fflush(stdout);
  return rc == ERROR_SUCCESS;
}

}  // namespace

bool VirtualDisplayManager::apply_fallback_display_mode(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    std::wstring& out_gdi_device,
    DesktopRect& out_rect,
    bool* out_mode_changed,
    bool persist_missing_mode) {
  if (out_mode_changed) *out_mode_changed = false;
  std::wstring target_gdi;
  bool target_is_mtt_vdd = false;
  if (!find_fallback_active_display(target_gdi, target_is_mtt_vdd) || target_gdi.empty()) {
    std::fprintf(stderr, "[vdd] no active display available for fallback resolution switch\n");
    return false;
  }

  DEVMODEW cur{};
  cur.dmSize = sizeof(cur);
  if (!::EnumDisplaySettingsW(target_gdi.c_str(), ENUM_CURRENT_SETTINGS, &cur)) {
    std::fprintf(stderr, "[vdd] EnumDisplaySettingsW(CURRENT) failed on fallback %ls\n", target_gdi.c_str());
    return false;
  }

  if (!fallback_active_) {
    fallback_gdi_device_ = target_gdi;
    fallback_saved_dm_ = cur;
    fallback_mode_overridden_ = false;
    fallback_active_ = true;
  } else if (_wcsicmp(fallback_gdi_device_.c_str(), target_gdi.c_str()) != 0) {
    restore_fallback_display_if_needed();
    fallback_gdi_device_ = target_gdi;
    fallback_saved_dm_ = cur;
    fallback_mode_overridden_ = false;
    fallback_active_ = true;
  }

  DEVMODEW best_dm{};
  bool exact_res = false;
  if (!choose_best_display_mode_for_device(target_gdi.c_str(), req_w, req_h, req_fps, best_dm, exact_res)) {
    out_gdi_device = target_gdi;
    out_rect = DesktopRect{cur.dmPosition.x, cur.dmPosition.y, static_cast<int>(cur.dmPelsWidth), static_cast<int>(cur.dmPelsHeight)};
    return true;
  }

  if (persist_missing_mode && !exact_res && target_is_mtt_vdd) {
    persist_mtt_vdd_xml_resolution(req_w, req_h, req_fps);
  }

  const int hz_diff = std::abs(static_cast<int>(cur.dmDisplayFrequency) - static_cast<int>(best_dm.dmDisplayFrequency));
  const bool need_switch = (cur.dmPelsWidth != best_dm.dmPelsWidth ||
                            cur.dmPelsHeight != best_dm.dmPelsHeight ||
                            hz_diff > 5);
  if (!need_switch) {
    out_gdi_device = target_gdi;
    out_rect = DesktopRect{cur.dmPosition.x, cur.dmPosition.y, static_cast<int>(cur.dmPelsWidth), static_cast<int>(cur.dmPelsHeight)};
    std::printf("[vdd] fallback display already at %dx%d@%luHz (dev=%ls, req=%ux%u, exact=%d)\n",
                out_rect.width, out_rect.height, cur.dmDisplayFrequency,
                target_gdi.c_str(), req_w, req_h, exact_res ? 1 : 0);
    std::fflush(stdout);
    return true;
  }

  DEVMODEW desired_dm = best_dm;
  desired_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
  LONG rc = ::ChangeDisplaySettingsExW(target_gdi.c_str(), &desired_dm, nullptr, 0, nullptr);
  if (rc != DISP_CHANGE_SUCCESSFUL) {
    std::fprintf(stderr, "[vdd] ChangeDisplaySettingsExW(%ls -> %lux%lu@%lu) rc=%ld\n",
                 target_gdi.c_str(), desired_dm.dmPelsWidth, desired_dm.dmPelsHeight, desired_dm.dmDisplayFrequency, rc);
    if (!is_default_desktop_active()) {
      return false;
    }
    if (!apply_fallback_mode_via_ccd(target_gdi, desired_dm.dmPelsWidth, desired_dm.dmPelsHeight)) {
      return false;
    }
  }

  DEVMODEW probe_cur{};
  for (int w = 0; w < 10; ++w) {
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    probe_cur = {};
    probe_cur.dmSize = sizeof(probe_cur);
    if (::EnumDisplaySettingsW(target_gdi.c_str(), ENUM_CURRENT_SETTINGS, &probe_cur) &&
        probe_cur.dmPelsWidth == desired_dm.dmPelsWidth &&
        probe_cur.dmPelsHeight == desired_dm.dmPelsHeight) {
      break;
    }
  }

  if (probe_cur.dmPelsWidth == 0 || probe_cur.dmPelsHeight == 0) {
    return false;
  }
  fallback_mode_overridden_ = (probe_cur.dmPelsWidth != fallback_saved_dm_.dmPelsWidth ||
                               probe_cur.dmPelsHeight != fallback_saved_dm_.dmPelsHeight ||
                               std::abs(static_cast<int>(probe_cur.dmDisplayFrequency) - static_cast<int>(fallback_saved_dm_.dmDisplayFrequency)) > 5);
  out_gdi_device = target_gdi;
  out_rect = DesktopRect{
      probe_cur.dmPosition.x,
      probe_cur.dmPosition.y,
      static_cast<int>(probe_cur.dmPelsWidth),
      static_cast<int>(probe_cur.dmPelsHeight)};
  if (out_mode_changed) *out_mode_changed = true;
  std::printf("[vdd] fallback display resized dev=%ls rect=%dx%d@%luHz (req=%ux%u, exact=%d, orig=%lux%lu, mtt=%d)\n",
              target_gdi.c_str(), out_rect.width, out_rect.height, probe_cur.dmDisplayFrequency,
              req_w, req_h, exact_res ? 1 : 0,
              fallback_saved_dm_.dmPelsWidth, fallback_saved_dm_.dmPelsHeight,
              target_is_mtt_vdd ? 1 : 0);
  std::fflush(stdout);
  return true;
}

bool VirtualDisplayManager::activate_fallback(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    std::wstring& out_gdi_device,
    DesktopRect& out_rect,
    bool* out_mode_changed,
    bool persist_missing_mode) {
  if (!apply_fallback_display_mode(req_w, req_h, req_fps, out_gdi_device, out_rect, out_mode_changed, persist_missing_mode)) {
    return false;
  }
  ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
  return true;
}

bool VirtualDisplayManager::reconfigure_fallback(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    std::wstring& out_gdi_device,
    DesktopRect& out_rect,
    bool* out_mode_changed,
    bool persist_missing_mode) {
  return apply_fallback_display_mode(req_w, req_h, req_fps, out_gdi_device, out_rect, out_mode_changed, persist_missing_mode);
}

void VirtualDisplayManager::restore_fallback_display_if_needed() {
  if (!fallback_active_) {
    return;
  }
  if (fallback_mode_overridden_ &&
      !fallback_gdi_device_.empty() &&
      fallback_saved_dm_.dmPelsWidth >= 640 &&
      fallback_saved_dm_.dmPelsHeight >= 480) {
    std::wstring restore_gdi = fallback_gdi_device_;
    DEVMODEW restore_dm = fallback_saved_dm_;
    restore_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
    LONG rc = ::ChangeDisplaySettingsExW(restore_gdi.c_str(), &restore_dm, nullptr, 0, nullptr);
    if (rc != DISP_CHANGE_SUCCESSFUL) {
      std::wstring active_gdi;
      bool active_mtt = false;
      if (find_fallback_active_display(active_gdi, active_mtt) && !active_gdi.empty() &&
          _wcsicmp(active_gdi.c_str(), restore_gdi.c_str()) != 0) {
        restore_gdi = active_gdi;
        rc = ::ChangeDisplaySettingsExW(restore_gdi.c_str(), &restore_dm, nullptr, 0, nullptr);
      }
    }
    if (rc == DISP_CHANGE_SUCCESSFUL) {
      std::printf("[vdd] restored original fallback display mode %lux%lu@%luHz on %ls\n",
                  fallback_saved_dm_.dmPelsWidth, fallback_saved_dm_.dmPelsHeight,
                  fallback_saved_dm_.dmDisplayFrequency, restore_gdi.c_str());
      std::fflush(stdout);
    } else if (is_default_desktop_active()) {
      apply_fallback_mode_via_ccd(restore_gdi, fallback_saved_dm_.dmPelsWidth, fallback_saved_dm_.dmPelsHeight);
    }
  }
  fallback_active_ = false;
  fallback_mode_overridden_ = false;
  fallback_gdi_device_.clear();
  fallback_saved_dm_ = {};
}

size_t VirtualDisplayManager::clamp_offscreen_windows_if_privacy() {
  if (!is_active() || !privacy_active_ || !is_default_desktop_active()) {
    return 0;
  }
  size_t active_phys = 0, active_vdd = 0;
  query_active_display_counts(active_phys, active_vdd);
  if (active_vdd == 0 || (!privacy_curtain_active_ && active_phys > 0)) {
    return 0;
  }
  sync_to_active_desktop();
  HDESK desk = ::OpenDesktopW(L"Default", 0, FALSE, DESKTOP_READOBJECTS | DESKTOP_ENUMERATE | DESKTOP_WRITEOBJECTS);
  if (!desk) {
    desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, DESKTOP_READOBJECTS | DESKTOP_ENUMERATE);
  }
  if (!desk) {
    return 0;
  }

  WindowClampCtx ctx{};
  ctx.curtain_mode = privacy_curtain_active_;
  if (!query_primary_work_area(vdd_gdi_device_, ctx.work, &ctx.vdd_mon)) {
    ::CloseDesktop(desk);
    return 0;
  }
  ::EnumDesktopWindows(desk, clamp_desktop_window_proc, reinterpret_cast<LPARAM>(&ctx));
  ::CloseDesktop(desk);
  return ctx.moved;
}

int VirtualDisplayManager::run_window_clamp_self_test() {
  const RECT work{0, 0, 2800, 1680};

  // 1. Off-screen WeChat window on disconnected secondary monitor (3826,95)-(5288,1786) -> pulls onto virtual screen and fits work height
  const RECT wx{3826, 95, 5288, 1786};
  if (!needs_clamp_to_work_area(wx, work, false)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: expected offscreen WeChat rect to need clamp\n");
    return 1;
  }
  const RECT wx_out = clamp_rect_to_work_area(wx, work);
  if (wx_out.left != 1338 || wx_out.top != 0 || wx_out.right != 2800 || wx_out.bottom != 1680) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: unexpected WeChat clamp (%ld,%ld)-(%ld,%ld)\n",
                 wx_out.left, wx_out.top, wx_out.right, wx_out.bottom);
    return 1;
  }

  // 2. Left-snapped window with Windows 11 drop-shadow overhang (-9,331)-(1447,1351) stays untouched
  const RECT shadow_win{-9, 331, 1447, 1351};
  if (needs_clamp_to_work_area(shadow_win, work, true)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: erroneously clamped edge-snapped shadow window\n");
    return 1;
  }

  // 3. Sentinel minimized (-32000,-32000) rect is ignored
  const RECT sentinel{-32000, -32000, -31647, -31944};
  if (needs_clamp_to_work_area(sentinel, work, false)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: erroneously treated -32000 sentinel as normal rect\n");
    return 1;
  }

  // 4. Barely peeking window (2780,100)-(3980,900) with <120px overlap pulls completely into work area
  const RECT sliver{2780, 100, 3980, 900};
  if (!needs_clamp_to_work_area(sliver, work, true)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: expected thin sliver window to be clamped\n");
    return 1;
  }

  // 5. Curtain mode pulls half-offscreen windows spilling onto privacy-covered physical displays (e.g., VS Code / Telegram)
  const RECT work_1920{0, 0, 1920, 1140};
  const RECT half_off_vscode{1450, 0, 2575, 759};
  if (!needs_clamp_to_work_area(half_off_vscode, work_1920, true, true)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: expected curtain-mode half-offscreen VS Code to clamp\n");
    return 1;
  }
  const RECT half_off_tg{558, 96, 2125, 1638};
  if (!needs_clamp_to_work_area(half_off_tg, work_1920, true, true)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: expected curtain-mode bottom/right-spilling Telegram to clamp\n");
    return 1;
  }
  const RECT shadow_1920{-9, 0, 1929, 1149};
  if (needs_clamp_to_work_area(shadow_1920, work_1920, true, true)) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: erroneously clamped maximized shadow window in curtain mode\n");
    return 1;
  }
  // 6. Minimized browser with tiny saved normal rect on secondary monitor clamps safely into virtual work area
  const RECT tiny_edge{4357, 0, 4439, 26};
  const RECT edge_out = clamp_rect_to_work_area(tiny_edge, work_1920);
  if (edge_out.left < 0 || edge_out.right > 1920 || edge_out.top < 0 || edge_out.bottom > 1140) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: tiny Edge rect not clamped into work area\n");
    return 1;
  }
  const RECT sliver_out = clamp_rect_to_work_area(sliver, work);
  if (sliver_out.left != 1600 || sliver_out.top != 100 || sliver_out.right != 2800 || sliver_out.bottom != 900) {
    std::fprintf(stderr, "[window-clamp-test] FAILED: unexpected sliver clamp (%ld,%ld)-(%ld,%ld)\n",
                 sliver_out.left, sliver_out.top, sliver_out.right, sliver_out.bottom);
    return 1;
  }

  std::printf("[window-clamp-test] PASS off-screen clamp, drop-shadow preservation, and sentinel guard\n");
  return 0;
}

int VirtualDisplayManager::run_extend_position_self_test() {
  const std::vector<DesktopRect> single_phys = {
      DesktopRect{0, 0, 1920, 1080},
  };
  POINTL pos{};
  compute_extend_display_position(single_phys, 2800, 1752, 0, pos);
  if (pos.x != 1920 || pos.y != 0) {
    std::fprintf(stderr, "[extend-pos-test] FAILED single RIGHT: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  compute_extend_display_position(single_phys, 2800, 1752, 1, pos);
  if (pos.x != -2800 || pos.y != 0) {
    std::fprintf(stderr, "[extend-pos-test] FAILED single LEFT: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  compute_extend_display_position(single_phys, 2800, 1752, 2, pos);
  if (pos.x != 0 || pos.y != -1752) {
    std::fprintf(stderr, "[extend-pos-test] FAILED single TOP: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  compute_extend_display_position(single_phys, 2800, 1752, 3, pos);
  if (pos.x != 0 || pos.y != 1080) {
    std::fprintf(stderr, "[extend-pos-test] FAILED single BOTTOM: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }

  // Dual physical monitors: primary at (0,0) 1920x1080 + secondary at (-1280,0) 1280x1024
  const std::vector<DesktopRect> dual_phys = {
      DesktopRect{-1280, 0, 1280, 1024},
      DesktopRect{0, 0, 1920, 1080},
  };
  compute_extend_display_position(dual_phys, 1752, 2800, 1, pos);
  if (pos.x != -3032 || pos.y != 0) {
    std::fprintf(stderr, "[extend-pos-test] FAILED dual LEFT portrait: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  compute_extend_display_position(dual_phys, 1752, 2800, 0, pos);
  if (pos.x != 1920 || pos.y != 0) {
    std::fprintf(stderr, "[extend-pos-test] FAILED dual RIGHT portrait: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  compute_extend_display_position(std::vector<DesktopRect>{}, 2800, 1752, 0, pos);
  if (pos.x != 0 || pos.y != 0) {
    std::fprintf(stderr, "[extend-pos-test] FAILED headless fallback: got (%ld,%ld)\n", pos.x, pos.y);
    return 1;
  }
  std::printf("[extend-pos-test] PASS extend display layout calculation (single, dual, negative coords, portrait)\n");
  return 0;
}

namespace {
std::string build_stable_display_id_from_path(
    const DISPLAYCONFIG_PATH_INFO& p,
    const DISPLAYCONFIG_TARGET_DEVICE_NAME* tname,
    bool is_virtual);
}  // namespace

int VirtualDisplayManager::run_vdd_restore_self_test() {
  auto make_path = [](UINT32 src_id, UINT32 src_mode, UINT32 tgt_id, UINT32 tgt_mode,
                      DISPLAYCONFIG_VIDEO_OUTPUT_TECHNOLOGY tech,
                      DISPLAYCONFIG_ROTATION rot, UINT32 rr_n, UINT32 rr_d, bool active) {
    DISPLAYCONFIG_PATH_INFO p{};
    p.sourceInfo.adapterId = {100, 0};
    p.sourceInfo.id = src_id;
    p.sourceInfo.modeInfoIdx = src_mode;
    p.targetInfo.adapterId = {100, 0};
    p.targetInfo.id = tgt_id;
    p.targetInfo.modeInfoIdx = tgt_mode;
    p.targetInfo.outputTechnology = tech;
    p.targetInfo.rotation = rot;
    p.targetInfo.scaling = DISPLAYCONFIG_SCALING_IDENTITY;
    p.targetInfo.refreshRate = {rr_n, rr_d};
    p.targetInfo.scanLineOrdering = DISPLAYCONFIG_SCANLINE_ORDERING_PROGRESSIVE;
    p.targetInfo.targetAvailable = TRUE;
    p.flags = active ? DISPLAYCONFIG_PATH_ACTIVE : 0;
    return p;
  };
  auto make_src_mode = [](UINT32 id, UINT32 w, UINT32 h, LONG x, LONG y) {
    DISPLAYCONFIG_MODE_INFO m{};
    m.infoType = DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE;
    m.id = id;
    m.adapterId = {100, 0};
    m.sourceMode.width = w;
    m.sourceMode.height = h;
    m.sourceMode.position = {x, y};
    m.sourceMode.pixelFormat = DISPLAYCONFIG_PIXELFORMAT_32BPP;
    return m;
  };
  auto make_tgt_mode = [](UINT32 id, UINT32 w, UINT32 h) {
    DISPLAYCONFIG_MODE_INFO m{};
    m.infoType = DISPLAYCONFIG_MODE_INFO_TYPE_TARGET;
    m.id = id;
    m.adapterId = {100, 0};
    m.targetMode.targetVideoSignalInfo.activeSize = {w, h};
    return m;
  };

  const std::vector<DISPLAYCONFIG_MODE_INFO> backup_modes = {
      make_tgt_mode(4354, 2560, 1440),               // 0
      make_src_mode(0, 2560, 1440, 0, 0),            // 1: external DP primary
      make_tgt_mode(4353, 3840, 2160),               // 2
      make_src_mode(1, 2160, 3840, 2560, 0),         // 3: internal rotated portrait
  };
  const std::vector<DISPLAYCONFIG_PATH_INFO> backup_paths = {
      make_path(0, 1, 4354, 0, DISPLAYCONFIG_OUTPUT_TECHNOLOGY_DISPLAYPORT_EXTERNAL,
                DISPLAYCONFIG_ROTATION_IDENTITY, 143998, 1000, true),
      make_path(1, 3, 4353, 2, DISPLAYCONFIG_OUTPUT_TECHNOLOGY_INTERNAL,
                DISPLAYCONFIG_ROTATION_ROTATE90, 59997, 1000, true),
      make_path(2, DISPLAYCONFIG_PATH_MODE_IDX_INVALID, 9999, DISPLAYCONFIG_PATH_MODE_IDX_INVALID,
                DISPLAYCONFIG_OUTPUT_TECHNOLOGY_OTHER, DISPLAYCONFIG_ROTATION_IDENTITY, 60, 1, true),
      make_path(3, DISPLAYCONFIG_PATH_MODE_IDX_INVALID, 4355, DISPLAYCONFIG_PATH_MODE_IDX_INVALID,
                DISPLAYCONFIG_OUTPUT_TECHNOLOGY_HDMI, DISPLAYCONFIG_ROTATION_IDENTITY, 60, 1, false),
  };

  auto include_mock_physical = [](LUID, UINT32 tgt_id) { return tgt_id != 9999; };
  const auto expected = extract_physical_targets_filtered(backup_paths, backup_modes, include_mock_physical);
  if (expected.size() != 2 || expected[0].target_id != 4354 || !expected[0].is_primary ||
      expected[1].target_id != 4353 || expected[1].is_primary) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: unexpected extracted expectations (count=%zu)\n",
                 expected.size());
    return 1;
  }

  // Case 1: Only internal eDP panel returned active (DP external monitor missed wake).
  const std::vector<DISPLAYCONFIG_MODE_INFO> laptop_only_modes = {
      make_src_mode(1, 2160, 3840, 0, 0),
  };
  const std::vector<DISPLAYCONFIG_PATH_INFO> laptop_only_paths = {
      make_path(1, 0, 4353, DISPLAYCONFIG_PATH_MODE_IDX_INVALID,
                DISPLAYCONFIG_OUTPUT_TECHNOLOGY_INTERNAL, DISPLAYCONFIG_ROTATION_ROTATE90, 59997, 1000, true),
  };
  const auto dropped_dp = evaluate_restored_topology(expected, laptop_only_paths, laptop_only_modes);
  if (dropped_dp.all_targets_active || dropped_dp.missing_targets.size() != 1 ||
      dropped_dp.missing_targets[0] != 4354) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: expected missing DP target 4354\n");
    return 1;
  }

  // Case 2: Both active, but primary flipped to internal panel (0,0) instead of DP external.
  const std::vector<DISPLAYCONFIG_MODE_INFO> flipped_modes = {
      make_src_mode(0, 2560, 1440, 2160, 0),
      make_src_mode(1, 2160, 3840, 0, 0),
  };
  const std::vector<DISPLAYCONFIG_PATH_INFO> flipped_paths = {
      make_path(0, 0, 4354, DISPLAYCONFIG_PATH_MODE_IDX_INVALID,
                DISPLAYCONFIG_OUTPUT_TECHNOLOGY_DISPLAYPORT_EXTERNAL, DISPLAYCONFIG_ROTATION_IDENTITY, 143998, 1000, true),
      make_path(1, 1, 4353, DISPLAYCONFIG_PATH_MODE_IDX_INVALID,
                DISPLAYCONFIG_OUTPUT_TECHNOLOGY_INTERNAL, DISPLAYCONFIG_ROTATION_ROTATE90, 59997, 1000, true),
  };
  const auto flipped = evaluate_restored_topology(expected, flipped_paths, flipped_modes);
  if (!flipped.all_targets_active || flipped.primary_ok) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: expected primary mismatch detection\n");
    return 1;
  }

  // Case 3: Exact physical topology restored (DP external primary + internal secondary).
  const auto matched = evaluate_restored_topology(expected, backup_paths, backup_modes);
  if (!matched.all_targets_active || !matched.primary_ok || matched.active_matched != 2) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: expected healthy restore match\n");
    return 1;
  }

  // Case 4: Relaxed timing builder keeps source positions/rotation while clearing target mode indices.
  std::vector<DISPLAYCONFIG_PATH_INFO> rpaths;
  std::vector<DISPLAYCONFIG_MODE_INFO> rmodes;
  build_relaxed_timing_config(backup_paths, backup_modes, false, rpaths, rmodes);
  if (rpaths.size() != 3 || rmodes.size() != 2 ||
      rpaths[0].targetInfo.modeInfoIdx != DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
      rpaths[1].targetInfo.modeInfoIdx != DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
      rpaths[0].sourceInfo.modeInfoIdx != 0 || rmodes[0].sourceMode.position.x != 0 ||
      rpaths[1].sourceInfo.modeInfoIdx != 1 || rmodes[1].sourceMode.position.x != 2560 ||
      rpaths[0].targetInfo.refreshRate.Numerator != 143998 ||
      rpaths[1].targetInfo.rotation != DISPLAYCONFIG_ROTATION_ROTATE90) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: relaxed config layout mismatch\n");
    return 1;
  }

  build_relaxed_timing_config(backup_paths, backup_modes, true, rpaths, rmodes);
  if (rpaths[0].targetInfo.refreshRate.Numerator != 0 || rpaths[0].targetInfo.refreshRate.Denominator != 0 ||
      rpaths[0].targetInfo.scanLineOrdering != DISPLAYCONFIG_SCANLINE_ORDERING_UNSPECIFIED) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: unconstrained refresh clear mismatch\n");
    return 1;
  }

  // Test fallback display mode chooser & MttVDD vdd_settings.xml resolution helper.
  std::vector<DisplayModeEntry> sample_modes{
      {800, 600, 60, 32},
      {1920, 1080, 30, 32},
      {1920, 1080, 60, 32},
      {2100, 1314, 60, 32},
      {2560, 1440, 60, 32},
      {2800, 1752, 60, 32},
  };
  size_t picked = 0;
  bool exact = false;
  if (!pick_best_display_mode_entry(sample_modes, 1920, 1080, 60, picked, exact) ||
      !exact || sample_modes[picked].width != 1920 || sample_modes[picked].hz != 60) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: exact mode selection mismatch\n");
    return 1;
  }
  if (!pick_best_display_mode_entry(sample_modes, 2560, 1600, 60, picked, exact) ||
      exact || (sample_modes[picked].width != 2800 && sample_modes[picked].width != 2100)) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: 16:10 aspect fallback selected %ux%u\n",
                 sample_modes[picked].width, sample_modes[picked].height);
    return 1;
  }
  const std::string base_xml =
      "<vdd_settings><resolutions>"
      "<resolution><width>2800</width><height>1752</height><refresh_rate>30</refresh_rate></resolution>"
      "</resolutions></vdd_settings>";
  std::string out_xml;
  bool mod = false;
  if (!upsert_mtt_vdd_xml_resolution(base_xml, 2800, 1752, 60, out_xml, mod) || mod) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: duplicate XML entry should not modify\n");
    return 1;
  }
  if (!upsert_mtt_vdd_xml_resolution(base_xml, 2560, 1600, 60, out_xml, mod) || !mod ||
      out_xml.find("<width>2560</width>") == std::string::npos ||
      out_xml.find("<height>1600</height>") == std::string::npos) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: XML resolution insertion mismatch\n");
    return 1;
  }
  {
    // Exceeding IddCx's target-mode budget with 6 global refresh rates should evict oldest non-standard entries.
    std::string crowded = "<vdd_settings><global>";
    for (int i = 0; i < 6; ++i) crowded += "<g_refresh_rate>60</g_refresh_rate>";
    crowded += "</global><resolutions><resolution><width>1920</width><height>1080</height><refresh_rate>60</refresh_rate></resolution>";
    for (int i = 0; i < 19; ++i) {
      crowded += "<resolution><width>" + std::to_string(1000 + i * 2) + "</width><height>900</height><refresh_rate>60</refresh_rate></resolution>";
    }
    crowded += "</resolutions></vdd_settings>";
    if (!upsert_mtt_vdd_xml_resolution(crowded, 3088, 1440, 60, out_xml, mod) || !mod ||
        out_xml.find("<width>1920</width>") == std::string::npos ||
        out_xml.find("<width>1000</width>") != std::string::npos ||
        out_xml.find("<width>3088</width>") == std::string::npos) {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: crowded MttVDD XML eviction mismatch\n");
      return 1;
    }
  }
  if (!is_mtt_vdd_text(L"Generic Monitor (VDD by MTT)") ||
      !is_mtt_vdd_text(L"\\\\?\\DISPLAY#MTT1337#1&28a6823a&0&UID256#{e6f07b5f-ee97-4a90-b076-33f57bf4eaa7}") ||
      !is_mtt_vdd_text(L"Virtual Display Driver") ||
      is_mtt_vdd_text(L"DELL U2723QE")) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: MttVDD identifier match mismatch\n");
    return 1;
  }
  {
    DISPLAYCONFIG_TARGET_DEVICE_NAME mtt_tn{};
    std::wcscpy(mtt_tn.monitorFriendlyDeviceName, L"Generic Monitor (VDD by MTT)");
    std::wcscpy(mtt_tn.monitorDevicePath, L"\\\\?\\DISPLAY#MTT1337#1&28a6823a&0&UID256#{e6f07b5f}");
    bool mtt_flag = false;
    if (!is_mtt_or_generic_virtual_target_info(mtt_tn, &mtt_flag) || !mtt_flag) {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: MttVDD target info should classify as virtual\n");
      return 1;
    }
    DISPLAYCONFIG_TARGET_DEVICE_NAME idd_tn{};
    std::wcscpy(idd_tn.monitorFriendlyDeviceName, L"Indirect Display Driver");
    if (!is_mtt_or_generic_virtual_target_info(idd_tn, &mtt_flag) || mtt_flag) {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: generic indirect display target classification mismatch\n");
      return 1;
    }
    DISPLAYCONFIG_TARGET_DEVICE_NAME phys_tn{};
    std::wcscpy(phys_tn.monitorFriendlyDeviceName, L"DELL U2723QE");
    std::wcscpy(phys_tn.monitorDevicePath, L"\\\\?\\DISPLAY#DELA1D2#5&1234&0&UID4352#{e6f07b5f}");
    if (is_mtt_or_generic_virtual_target_info(phys_tn, &mtt_flag) || mtt_flag) {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: physical monitor should not classify as virtual\n");
      return 1;
    }
    DISPLAYCONFIG_PATH_INFO dummy_p{};
    if (build_stable_display_id_from_path(dummy_p, &mtt_tn, should_use_canonical_vdd_id(false, true, false)) != "vdd" ||
        build_stable_display_id_from_path(dummy_p, &mtt_tn, should_use_canonical_vdd_id(false, true, true)) == "vdd" ||
        build_stable_display_id_from_path(dummy_p, &mtt_tn, should_use_canonical_vdd_id(true, true, true)) != "vdd" ||
        build_stable_display_id_from_path(dummy_p, &phys_tn, should_use_canonical_vdd_id(false, false, false)) == "vdd") {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: canonical VDD display ID decision mismatch\n");
      return 1;
    }
  }
  if (!should_replug_vdd_for_mode_change(false, false, true) ||
      !should_replug_vdd_for_mode_change(true, false, true) ||
      should_replug_vdd_for_mode_change(true, true, true) ||
      should_replug_vdd_for_mode_change(true, false, false)) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: ParsecVDA mode-change replug decision mismatch\n");
    return 1;
  }

  // Custom ParsecVDA slot pairing keeps both landscape and portrait dimensions without clobbering each other
  // across generic tablet (e.g. 16:10 2560x1600) and phone (e.g. 20:9 2400x1080) aspect ratios.
  std::array<CustomVddSlot, 5> slots{{
      {true, 3840, 2160, 60},
      {true, 2560, 1440, 120},
      {true, 1920, 1200, 120},
      {true, 1920, 1080, 120},
      {true, 1280, 720, 120},
  }};
  const auto tablet_plan = plan_custom_vdd_slots(slots, 2560, 1600, 60);
  if (!tablet_plan.modified[4] || !tablet_plan.modified[3] ||
      tablet_plan.modified[0] || tablet_plan.modified[1] || tablet_plan.modified[2] ||
      slots[4].width != 2560 || slots[4].height != 1600 ||
      slots[3].width != 1600 || slots[3].height != 2560) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: paired tablet portrait/landscape slot allocation mismatch\n");
    return 1;
  }
  const auto rotate_plan = plan_custom_vdd_slots(slots, 1600, 2560, 60);
  for (int i = 0; i < 5; ++i) {
    if (rotate_plan.modified[i]) {
      std::fprintf(stderr, "[vdd-restore-test] FAILED: rotation toggle should reuse pre-registered slot %d\n", i);
      return 1;
    }
  }
  std::array<CustomVddSlot, 5> empty_slots{};
  const auto phone_plan = plan_custom_vdd_slots(empty_slots, 2400, 1080, 90);
  if (!phone_plan.modified[0] || !phone_plan.modified[1] ||
      empty_slots[0].width != 2400 || empty_slots[0].height != 1080 || empty_slots[0].hz != 90 ||
      empty_slots[1].width != 1080 || empty_slots[1].height != 2400 || empty_slots[1].hz != 90) {
    std::fprintf(stderr, "[vdd-restore-test] FAILED: phone empty slot paired fill mismatch\n");
    return 1;
  }

  std::printf("[vdd-restore-test] PASS target verification, primary guard, relaxed timing, and fallback mode selection\n");
  return 0;
}

namespace {

constexpr uint32_t kWinDpiVals[] = {100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500};
constexpr int32_t kDisplayConfigDeviceInfoGetDpiScale = -3;
constexpr int32_t kDisplayConfigDeviceInfoSetDpiScale = -4;

struct DisplayConfigSourceDpiScaleGet {
  DISPLAYCONFIG_DEVICE_INFO_HEADER header{};
  int32_t minScaleRel = 0;
  int32_t curScaleRel = 0;
  int32_t maxScaleRel = 0;
};

struct DisplayConfigSourceDpiScaleSet {
  DISPLAYCONFIG_DEVICE_INFO_HEADER header{};
  int32_t scaleRel = 0;
};

int32_t compute_dpi_scale_rel(int32_t min_rel, int32_t max_rel, uint32_t target_percent) {
  const int rec_idx = std::max(0, static_cast<int>(-min_rel));
  const int count = static_cast<int>(sizeof(kWinDpiVals) / sizeof(kWinDpiVals[0]));
  int best_idx = 0;
  int best_diff = 100000;
  for (int i = 0; i < count; ++i) {
    int diff = std::abs(static_cast<int>(kWinDpiVals[i]) - static_cast<int>(target_percent));
    if (diff < best_diff) {
      best_diff = diff;
      best_idx = i;
    }
  }
  int32_t rel = static_cast<int32_t>(best_idx - rec_idx);
  if (min_rel > max_rel) {
    return rel;
  }
  return std::clamp(rel, min_rel, max_rel);
}

class ConsoleUserImpersonationGuard {
 public:
  ConsoleUserImpersonationGuard() {
    DWORD sid = ::WTSGetActiveConsoleSessionId();
    if (sid != 0xFFFFFFFF && ::WTSQueryUserToken(sid, &tok_) && tok_) {
      if (::ImpersonateLoggedOnUser(tok_)) {
        impersonating_ = true;
      }
    }
  }
  ~ConsoleUserImpersonationGuard() {
    if (impersonating_) {
      ::RevertToSelf();
    }
    if (tok_) {
      ::CloseHandle(tok_);
    }
  }

 private:
  HANDLE tok_ = nullptr;
  bool impersonating_ = false;
};

bool set_source_dpi_scale_rel(LUID adapter_id, UINT32 source_id, int32_t rel) {
  DisplayConfigSourceDpiScaleSet set_pkt{};
  set_pkt.header.type = static_cast<DISPLAYCONFIG_DEVICE_INFO_TYPE>(kDisplayConfigDeviceInfoSetDpiScale);
  set_pkt.header.size = sizeof(set_pkt);
  set_pkt.header.adapterId = adapter_id;
  set_pkt.header.id = source_id;
  set_pkt.scaleRel = rel;
  return ::DisplayConfigSetDeviceInfo(&set_pkt.header) == ERROR_SUCCESS;
}

}  // namespace

int VirtualDisplayManager::run_dpi_scale_self_test() {
  // Recommended 125% -> min=-1 (100%), max=5 (250%): 100->-1, 125->0, 150->1, 200->3, 250->5.
  if (compute_dpi_scale_rel(-1, 5, 100) != -1 ||
      compute_dpi_scale_rel(-1, 5, 125) != 0 ||
      compute_dpi_scale_rel(-1, 5, 150) != 1 ||
      compute_dpi_scale_rel(-1, 5, 200) != 3 ||
      compute_dpi_scale_rel(-1, 5, 250) != 5 ||
      compute_dpi_scale_rel(-1, 5, 140) != 1 ||
      compute_dpi_scale_rel(0, 3, 100) != 0 ||
      compute_dpi_scale_rel(-2, 4, 150) != 0 ||
      compute_dpi_scale_rel(-2, 4, 200) != 2) {
    std::fprintf(stderr, "[dpi-scale-test] FAILED relative DPI step mapping\n");
    return 1;
  }
  std::printf("[dpi-scale-test] PASS relative Windows DPI scale computation\n");
  return 0;
}

void VirtualDisplayManager::restore_display_scale_if_needed() {
  if (!dpi_overridden_) {
    return;
  }
  if (dpi_saved_is_physical_ && is_default_desktop_active()) {
    ConsoleUserImpersonationGuard imp;
    if (set_source_dpi_scale_rel(dpi_saved_adapter_, dpi_saved_source_id_, dpi_saved_rel_)) {
      std::printf("[vdd] restored original physical display DPI scale (rel=%d)\n", dpi_saved_rel_);
      std::fflush(stdout);
    }
  }
  dpi_overridden_ = false;
  dpi_saved_is_physical_ = false;
  dpi_saved_source_id_ = 0;
  dpi_saved_rel_ = 0;
}

bool VirtualDisplayManager::apply_display_scale_percent(const wchar_t* gdi_device, uint32_t scale_percent) {
  if (scale_percent == 0) {
    restore_display_scale_if_needed();
    return true;
  }
  if (!is_default_desktop_active()) {
    return false;
  }
  sync_to_active_desktop();

  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }

  const DISPLAYCONFIG_PATH_INFO* target_path = nullptr;
  std::wstring matched_gdi;
  const bool have_pref = (gdi_device != nullptr && *gdi_device != L'\0');
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (have_pref && !gdi.empty() && _wcsicmp(gdi.c_str(), gdi_device) == 0) {
      target_path = &p;
      matched_gdi = gdi;
      break;
    }
    POINTL pos{};
    if (!target_path && find_source_mode_position(p, modes, pos) && pos.x == 0 && pos.y == 0) {
      target_path = &p;
      matched_gdi = gdi;
    }
  }
  if (!target_path) {
    target_path = &paths[0];
    matched_gdi = query_gdi_source_name(target_path->sourceInfo.adapterId, target_path->sourceInfo.id);
  }

  ConsoleUserImpersonationGuard imp;
  DisplayConfigSourceDpiScaleGet cur{};
  cur.header.type = static_cast<DISPLAYCONFIG_DEVICE_INFO_TYPE>(kDisplayConfigDeviceInfoGetDpiScale);
  cur.header.size = sizeof(cur);
  cur.header.adapterId = target_path->sourceInfo.adapterId;
  cur.header.id = target_path->sourceInfo.id;
  if (::DisplayConfigGetDeviceInfo(&cur.header) != ERROR_SUCCESS) {
    std::fprintf(stderr, "[vdd] DisplayConfigGetDeviceInfo(DPI) failed for %ls\n", matched_gdi.c_str());
    return false;
  }

  const bool target_is_physical = !is_parsec_target(target_path->targetInfo.adapterId, target_path->targetInfo.id);
  if (dpi_overridden_ &&
      (dpi_saved_source_id_ != target_path->sourceInfo.id ||
       !same_luid(dpi_saved_adapter_, target_path->sourceInfo.adapterId))) {
    restore_display_scale_if_needed();
  }
  if (!dpi_overridden_) {
    dpi_overridden_ = true;
    dpi_saved_is_physical_ = target_is_physical;
    dpi_saved_adapter_ = target_path->sourceInfo.adapterId;
    dpi_saved_source_id_ = target_path->sourceInfo.id;
    dpi_saved_rel_ = cur.curScaleRel;
  }

  const int32_t want_rel = compute_dpi_scale_rel(cur.minScaleRel, cur.maxScaleRel, scale_percent);
  if (cur.curScaleRel == want_rel) {
    std::printf("[vdd] display scale already %u%% (rel=%d, dev=%ls)\n",
                scale_percent, want_rel, matched_gdi.c_str());
    std::fflush(stdout);
    return true;
  }

  if (!set_source_dpi_scale_rel(target_path->sourceInfo.adapterId, target_path->sourceInfo.id, want_rel)) {
    std::fprintf(stderr, "[vdd] DisplayConfigSetDeviceInfo(DPI=%u%% rel=%d) failed on %ls\n",
                 scale_percent, want_rel, matched_gdi.c_str());
    return false;
  }
  std::printf("[vdd] applied display scale %u%% (rel=%d, dev=%ls)\n",
              scale_percent, want_rel, matched_gdi.c_str());
  std::fflush(stdout);
  return true;
}

void VirtualDisplayManager::deactivate() {
  restore_all_physical_overrides();
  restore_display_scale_if_needed();
  restore_fallback_display_if_needed();
  ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);

  const std::vector<DISPLAYCONFIG_PATH_INFO> saved_paths = backup_paths_;
  const std::vector<DISPLAYCONFIG_MODE_INFO> saved_modes = backup_modes_;
  const auto expected = extract_physical_targets_filtered(saved_paths, saved_modes, is_non_parsec_target);

  const bool fast_exit = g_vdd_fast_shutdown.load(std::memory_order_acquire);
  bool had_topology = topology_modified_;
  if (topology_modified_) {
    wait_topology_cooldown(fast_exit ? 150 : 1500);
    std::printf("[vdd] restoring physical display topology (privacy=%d, expected=%zu, fast=%d)...\n",
                privacy_active_ ? 1 : 0, expected.size(), fast_exit ? 1 : 0);
    std::fflush(stdout);
    restore_topology_buffers(saved_paths, saved_modes);
    last_topology_change_at_ = std::chrono::steady_clock::now();
    has_topology_timestamp_ = true;
    topology_modified_ = false;
    privacy_active_ = false;
    privacy_curtain_active_ = false;
    extend_active_ = false;
    extend_placement_ = 0;
  } else {
    extend_active_ = false;
    extend_placement_ = 0;
  }
  rejected_hz_w_ = rejected_hz_h_ = rejected_hz_cur_ = rejected_hz_req_ = 0;
  delete_backup_file();

  if (had_topology && vdd_index_ >= 0) {
    // Allow physical monitors and DP audio (nvhda64v) to settle before unplugging ParsecVDA.
    std::this_thread::sleep_for(std::chrono::milliseconds(fast_exit ? 80 : 250));
  }

  if (keeper_backed_) {
    if (vdd_index_ >= 0) {
      (void)keeper_.release();
      std::printf("[vdd] released virtual display index=%d via keeper\n", vdd_index_);
      std::fflush(stdout);
      mark_topology_changed_now();
      vdd_index_ = -1;
    }
    keeper_backed_ = false;
    keeper_.disconnect();
  } else if (vdd_index_ >= 0 && vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
    {
      std::lock_guard<std::mutex> lk(ioctl_mu_);
      parsec_vdd::VddRemoveDisplay(static_cast<HANDLE>(vdd_handle_), vdd_index_);
    }
    std::printf("[vdd] removed virtual display index=%d\n", vdd_index_);
    std::fflush(stdout);
    mark_topology_changed_now();
    vdd_index_ = -1;
  }

  if (had_topology && !expected.empty() && !fast_exit) {
    std::this_thread::sleep_for(std::chrono::milliseconds(350));
    std::vector<DISPLAYCONFIG_PATH_INFO> post_paths;
    std::vector<DISPLAYCONFIG_MODE_INFO> post_modes;
    if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, post_paths, post_modes)) {
      const auto post_v = evaluate_restored_topology(expected, post_paths, post_modes);
      if (!post_v.all_targets_active || !post_v.primary_ok) {
        std::fprintf(stderr,
                     "[vdd] post-unplug physical topology drifted (active=%zu/%zu primary_ok=%d missing=%s), re-applying\n",
                     post_v.active_matched, expected.size(), post_v.primary_ok ? 1 : 0,
                     format_target_ids(post_v.missing_targets).c_str());
        restore_topology_buffers(saved_paths, saved_modes);
        mark_topology_changed_now();
      }
    }
  }

  vdd_gdi_device_.clear();
  backup_paths_.clear();
  backup_modes_.clear();
  stop_keepalive_and_close();
  if (keeper_.is_connected()) {
    (void)keeper_.release();
    keeper_.disconnect();
  }
  ::SetThreadExecutionState(ES_CONTINUOUS);
}

void VirtualDisplayManager::sync_keeper_policy(
    bool privacy,
    bool extend,
    bool lock_on_disconnect,
    uint32_t grace_ms,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    bool ensure_connected_for_lock,
    bool curtain) {
  if (ensure_connected_for_lock && !keeper_.is_connected()) {
    if (keeper_.ensure_connected(true)) {
      KeeperStatus kst{};
      if (!keeper_.claim(kst)) {
        keeper_.disconnect();
      }
    }
  }
  if (!keeper_.is_connected()) {
    return;
  }
  (void)keeper_.set_policy(privacy, extend, lock_on_disconnect, grace_ms, req_w, req_h, req_fps, curtain);
}

void VirtualDisplayManager::release_stale_keeper_display_if_any() {
  if (keeper_backed_) {
    return;
  }
  if (!keeper_.ensure_connected(false)) {
    return;
  }
  KeeperStatus kst{};
  if (keeper_.status(kst) && kst.active) {
    std::printf("[vdd] releasing stale keeper virtual display index=%d\n", kst.index);
    std::fflush(stdout);
    (void)keeper_.release();
  }
  keeper_.disconnect();
}

void VirtualDisplayManager::detach_for_keeper_hold() {
  if (!keeper_backed_ && !keeper_.is_connected()) {
    return;
  }
  std::printf("[vdd] detaching from keeper (preserving virtual display index=%d and disconnect policy)\n", vdd_index_);
  std::fflush(stdout);
  keeper_.disconnect();
  keeper_backed_ = false;
  vdd_index_ = -1;
  topology_modified_ = false;
  privacy_active_ = false;
  privacy_curtain_active_ = false;
  extend_active_ = false;
  extend_placement_ = 0;
  vdd_gdi_device_.clear();
  backup_paths_.clear();
  backup_modes_.clear();
  ::SetThreadExecutionState(ES_CONTINUOUS);
}

void VirtualDisplayManager::deactivate_and_lock() {
  if (keeper_backed_ || keeper_.is_connected()) {
    std::printf("[vdd] locking workstation before releasing virtual display via keeper (index=%d)\n", vdd_index_);
    std::fflush(stdout);
    const bool ok = keeper_.lock_and_release(true);
    keeper_.disconnect();
    keeper_backed_ = false;
    vdd_index_ = -1;
    topology_modified_ = false;
    privacy_active_ = false;
    privacy_curtain_active_ = false;
    extend_active_ = false;
    extend_placement_ = 0;
    vdd_gdi_device_.clear();
    backup_paths_.clear();
    backup_modes_.clear();
    restore_all_physical_overrides();
    restore_fallback_display_if_needed();
    ::SetThreadExecutionState(ES_CONTINUOUS);
    if (ok) {
      return;
    }
  }
  // Fallback path (no keeper): lock FIRST so desktop never flashes unlocked on physical monitors.
  if (is_default_desktop_active()) {
    const BOOL locked = ::LockWorkStation();
    std::printf("[lock] LockWorkStation() -> %d (err=%lu)\n", locked ? 1 : 0, static_cast<unsigned long>(::GetLastError()));
    std::fflush(stdout);
    if (locked) {
      const auto min_wait = std::chrono::steady_clock::now() + std::chrono::milliseconds(150);
      const auto max_wait = std::chrono::steady_clock::now() + std::chrono::milliseconds(900);
      while (std::chrono::steady_clock::now() < max_wait) {
        if (!is_default_desktop_active() && std::chrono::steady_clock::now() >= min_wait) {
          break;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(30));
      }
    }
  }
  deactivate();
}

namespace {

std::string wide_to_utf8_display(const std::wstring& w) {
  if (w.empty()) return {};
  int need = ::WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), nullptr, 0, nullptr, nullptr);
  if (need <= 0) return {};
  std::string out(static_cast<size_t>(need), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), out.data(), need, nullptr, nullptr);
  return out;
}

std::string trim_ascii_copy(std::string s) {
  auto is_sp = [](unsigned char ch) { return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'; };
  while (!s.empty() && is_sp(static_cast<unsigned char>(s.front()))) s.erase(s.begin());
  while (!s.empty() && is_sp(static_cast<unsigned char>(s.back()))) s.pop_back();
  return s;
}

bool query_target_device_name_info(LUID adapter_id, UINT32 target_id, DISPLAYCONFIG_TARGET_DEVICE_NAME& out) {
  out = {};
  out.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_TARGET_NAME;
  out.header.size = sizeof(out);
  out.header.adapterId = adapter_id;
  out.header.id = target_id;
  return ::DisplayConfigGetDeviceInfo(&out.header) == ERROR_SUCCESS;
}

std::string build_stable_display_id_from_path(
    const DISPLAYCONFIG_PATH_INFO& p,
    const DISPLAYCONFIG_TARGET_DEVICE_NAME* tname,
    bool is_virtual) {
  if (is_virtual) {
    return "vdd";
  }
  if (tname && tname->monitorDevicePath[0] != L'\0') {
    std::string raw = wide_to_utf8_display(tname->monitorDevicePath);
    // Strip the volatile-looking interface GUID suffix #{...} so the ID stays concise and stable.
    size_t guid_pos = raw.find("#{");
    if (guid_pos != std::string::npos && guid_pos > 4) {
      raw.resize(guid_pos);
    }
    // Strip leading \\?\ prefix if present.
    if (raw.rfind("\\\\?\\", 0) == 0) {
      raw = raw.substr(4);
    }
    if (!raw.empty()) {
      return "win:" + raw;
    }
  }
  char buf[96]{};
  std::snprintf(buf, sizeof(buf), "win:a%lx_%lx_t%u",
                static_cast<unsigned long>(p.targetInfo.adapterId.HighPart),
                static_cast<unsigned long>(p.targetInfo.adapterId.LowPart),
                static_cast<unsigned>(p.targetInfo.id));
  return std::string(buf);
}

// Helper for C++20 char8_t string literals -> std::string.
inline std::string u8_to_str(const char8_t* s) {
  return std::string(reinterpret_cast<const char*>(s));
}

std::string resolve_friendly_display_name(
    const DISPLAYCONFIG_TARGET_DEVICE_NAME* tname,
    const std::wstring& gdi_name,
    bool is_virtual,
    int fallback_index) {
  if (is_virtual) {
    return u8_to_str(u8"虚拟显示器");
  }
  if (tname && tname->monitorFriendlyDeviceName[0] != L'\0') {
    std::string n = trim_ascii_copy(wide_to_utf8_display(tname->monitorFriendlyDeviceName));
    if (!n.empty()) {
      return n;
    }
  }
  if (!gdi_name.empty()) {
    DISPLAY_DEVICEW mon{};
    mon.cb = sizeof(mon);
    if (::EnumDisplayDevicesW(gdi_name.c_str(), 0, &mon, 0) && mon.DeviceString[0] != L'\0') {
      std::string s = trim_ascii_copy(wide_to_utf8_display(mon.DeviceString));
      if (!s.empty() &&
          s != "Generic PnP Monitor" &&
          s != "Generic Non-PnP Monitor" &&
          s != u8_to_str(u8"通用即插即用监视器") &&
          s != u8_to_str(u8"通用非即插即用监视器")) {
        return s;
      }
    }
  }
  return u8_to_str(u8"显示器 ") + std::to_string(std::max(1, fallback_index));
}

bool query_source_dpi_info(
    LUID adapter_id,
    UINT32 source_id,
    const DEVMODEW& dm,
    uint32_t& out_percent,
    int32_t* out_rel = nullptr,
    int32_t* out_min_rel = nullptr,
    int32_t* out_max_rel = nullptr) {
  out_percent = 100;
  if (VirtualDisplayManager::is_default_desktop_active()) {
    ConsoleUserImpersonationGuard imp;
    DisplayConfigSourceDpiScaleGet cur{};
    cur.header.type = static_cast<DISPLAYCONFIG_DEVICE_INFO_TYPE>(kDisplayConfigDeviceInfoGetDpiScale);
    cur.header.size = sizeof(cur);
    cur.header.adapterId = adapter_id;
    cur.header.id = source_id;
    if (::DisplayConfigGetDeviceInfo(&cur.header) == ERROR_SUCCESS) {
      const int count = static_cast<int>(sizeof(kWinDpiVals) / sizeof(kWinDpiVals[0]));
      const int rec_idx = std::max(0, static_cast<int>(-cur.minScaleRel));
      const int cur_idx = std::clamp(rec_idx + static_cast<int>(cur.curScaleRel), 0, count - 1);
      out_percent = kWinDpiVals[cur_idx];
      if (out_rel) *out_rel = cur.curScaleRel;
      if (out_min_rel) *out_min_rel = cur.minScaleRel;
      if (out_max_rel) *out_max_rel = cur.maxScaleRel;
      return true;
    }
  }
  // Fallback via shcore!GetDpiForMonitor using display center point.
  using GetDpiForMonitorFn = HRESULT(WINAPI*)(HMONITOR, int, UINT*, UINT*);
  static GetDpiForMonitorFn fn = []() -> GetDpiForMonitorFn {
    HMODULE mod = ::LoadLibraryW(L"shcore.dll");
    return mod ? reinterpret_cast<GetDpiForMonitorFn>(::GetProcAddress(mod, "GetDpiForMonitor")) : nullptr;
  }();
  if (fn && dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0) {
    POINT pt{
        dm.dmPosition.x + static_cast<LONG>(dm.dmPelsWidth / 2),
        dm.dmPosition.y + static_cast<LONG>(dm.dmPelsHeight / 2),
    };
    HMONITOR hmon = ::MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
    UINT dpi_x = 96, dpi_y = 96;
    if (hmon && SUCCEEDED(fn(hmon, 0 /* MDT_EFFECTIVE_DPI */, &dpi_x, &dpi_y)) && dpi_x >= 96) {
      uint32_t pct = static_cast<uint32_t>(std::lround(static_cast<double>(dpi_x) * 100.0 / 96.0));
      out_percent = std::clamp<uint32_t>(pct, 100, 500);
      return true;
    }
  }
  return false;
}

std::vector<DisplayModeOption> enumerate_supported_modes_for_gdi(
    const std::wstring& gdi_device,
    uint32_t cur_w,
    uint32_t cur_h,
    uint32_t native_w,
    uint32_t native_h) {
  std::set<std::pair<uint32_t, uint32_t>> uniq;
  if (cur_w >= 640 && cur_h >= 480) uniq.insert({cur_w, cur_h});
  if (native_w >= 640 && native_h >= 480) uniq.insert({native_w, native_h});
  DEVMODEW probe{};
  probe.dmSize = sizeof(probe);
  for (DWORD idx = 0; ::EnumDisplaySettingsW(gdi_device.c_str(), idx, &probe); ++idx) {
    if (probe.dmBitsPerPel != 32) continue;
    const uint32_t pw = probe.dmPelsWidth;
    const uint32_t ph = probe.dmPelsHeight;
    const bool valid_land = (pw >= 640 && ph >= 480 && pw <= 7680 && ph <= 4320);
    const bool valid_port = (ph > pw && pw >= 480 && ph >= 640 && pw <= 4320 && ph <= 7680);
    if (!valid_land && !valid_port) continue;
    uniq.insert({pw, ph});
    probe = {};
    probe.dmSize = sizeof(probe);
  }
  std::vector<DisplayModeOption> all;
  all.reserve(uniq.size());
  for (const auto& kv : uniq) {
    all.push_back({kv.first, kv.second});
  }
  std::sort(all.begin(), all.end(), [](const DisplayModeOption& a, const DisplayModeOption& b) {
    uint64_t area_a = static_cast<uint64_t>(a.width) * a.height;
    uint64_t area_b = static_cast<uint64_t>(b.width) * b.height;
    if (area_a != area_b) return area_a > area_b;
    return a.width > b.width;
  });
  constexpr size_t kMaxModes = 16;
  if (all.size() <= kMaxModes) {
    return all;
  }
  // Keep native, current, and evenly spaced / same-aspect modes up to kMaxModes.
  const double nat_aspect = (native_h > 0) ? (static_cast<double>(native_w) / static_cast<double>(native_h)) : (16.0 / 9.0);
  std::vector<DisplayModeOption> picked;
  auto contains = [&](uint32_t w, uint32_t h) {
    for (const auto& m : picked) {
      if (m.width == w && m.height == h) return true;
    }
    return false;
  };
  if (native_w > 0 && native_h > 0) picked.push_back({native_w, native_h});
  if (cur_w > 0 && cur_h > 0 && !contains(cur_w, cur_h)) picked.push_back({cur_w, cur_h});
  // First pass: same orientation and close aspect ratio.
  for (const auto& m : all) {
    if (picked.size() >= kMaxModes) break;
    if (contains(m.width, m.height)) continue;
    double asp = static_cast<double>(m.width) / static_cast<double>(std::max(1U, m.height));
    if (std::abs(asp - nat_aspect) <= 0.12) {
      picked.push_back(m);
    }
  }
  // Second pass: well-known standard resolutions supported by this display.
  static constexpr DisplayModeOption kCommon[] = {
      {3840, 2160}, {3440, 1440}, {2560, 1600}, {2560, 1440},
      {1920, 1200}, {1920, 1080}, {1680, 1050}, {1600, 900},
      {1440, 900},  {1366, 768},  {1280, 800},  {1280, 720},
  };
  for (const auto& c : kCommon) {
    if (picked.size() >= kMaxModes) break;
    if (uniq.count({c.width, c.height}) && !contains(c.width, c.height)) {
      picked.push_back(c);
    }
  }
  // Fill remaining slots from highest resolution down.
  for (const auto& m : all) {
    if (picked.size() >= kMaxModes) break;
    if (!contains(m.width, m.height)) picked.push_back(m);
  }
  std::sort(picked.begin(), picked.end(), [](const DisplayModeOption& a, const DisplayModeOption& b) {
    uint64_t area_a = static_cast<uint64_t>(a.width) * a.height;
    uint64_t area_b = static_cast<uint64_t>(b.width) * b.height;
    if (area_a != area_b) return area_a > area_b;
    return a.width > b.width;
  });
  return picked;
}

bool apply_physical_mode_via_ccd_for_gdi(const std::wstring& target_gdi, uint32_t req_w, uint32_t req_h) {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }
  int src_mode_idx = -1;
  for (const auto& p : paths) {
    if (p.sourceInfo.modeInfoIdx == DISPLAYCONFIG_PATH_MODE_IDX_INVALID ||
        p.sourceInfo.modeInfoIdx >= modes.size()) {
      continue;
    }
    if (modes[p.sourceInfo.modeInfoIdx].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) continue;
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (_wcsicmp(gdi.c_str(), target_gdi.c_str()) == 0) {
      src_mode_idx = static_cast<int>(p.sourceInfo.modeInfoIdx);
      break;
    }
  }
  if (src_mode_idx < 0) return false;
  modes[src_mode_idx].sourceMode.width = req_w;
  modes[src_mode_idx].sourceMode.height = req_h;
  const UINT32 flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
  LONG rc = ::SetDisplayConfig(
      static_cast<UINT32>(paths.size()), paths.data(),
      static_cast<UINT32>(modes.size()), modes.data(), flags);
  mark_topology_changed_now();
  return rc == ERROR_SUCCESS;
}

bool restore_single_physical_mode(const std::wstring& gdi_device, const DEVMODEW& saved_dm) {
  if (gdi_device.empty() || saved_dm.dmPelsWidth == 0 || saved_dm.dmPelsHeight == 0) return false;
  DEVMODEW cur{};
  cur.dmSize = sizeof(cur);
  if (::EnumDisplaySettingsW(gdi_device.c_str(), ENUM_CURRENT_SETTINGS, &cur) &&
      cur.dmPelsWidth == saved_dm.dmPelsWidth &&
      cur.dmPelsHeight == saved_dm.dmPelsHeight &&
      cur.dmDisplayFrequency == saved_dm.dmDisplayFrequency) {
    return true;
  }
  DEVMODEW restore_dm = saved_dm;
  restore_dm.dmSize = sizeof(restore_dm);
  restore_dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
  LONG rc = ::ChangeDisplaySettingsExW(gdi_device.c_str(), &restore_dm, nullptr, 0, nullptr);
  if (rc == DISP_CHANGE_SUCCESSFUL) {
    mark_topology_changed_now();
    return true;
  }
  return apply_physical_mode_via_ccd_for_gdi(gdi_device, saved_dm.dmPelsWidth, saved_dm.dmPelsHeight);
}

}  // namespace

std::wstring VirtualDisplayManager::physical_override_backup_file_path() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 48) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir + L"\\physical_override_backup.txt";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"ldq-physical-override-backup.txt";
}

void VirtualDisplayManager::persist_physical_override_backup() const {
  std::wstring path = physical_override_backup_file_path();
  if (physical_overrides_.empty()) {
    ::DeleteFileW(path.c_str());
    return;
  }
  std::ostringstream oss;
  oss << "LDQPO1\n";
  for (const auto& kv : physical_overrides_) {
    const auto& ov = kv.second;
    if (!ov.mode_overridden && !ov.dpi_overridden) continue;
    oss << ov.display_id << '\t'
        << (ov.mode_overridden ? 1 : 0) << '\t'
        << ov.saved_dm.dmPelsWidth << '\t'
        << ov.saved_dm.dmPelsHeight << '\t'
        << ov.saved_dm.dmDisplayFrequency << '\t'
        << ov.saved_dm.dmBitsPerPel << '\t'
        << (ov.dpi_overridden ? 1 : 0) << '\t'
        << ov.saved_adapter.HighPart << '\t'
        << ov.saved_adapter.LowPart << '\t'
        << ov.saved_source_id << '\t'
        << ov.saved_dpi_rel << '\n';
  }
  std::string data = oss.str();
  std::wstring tmp_path = path + L".tmp";
  HANDLE hf = ::CreateFileW(
      tmp_path.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS,
      FILE_ATTRIBUTE_NORMAL | FILE_FLAG_WRITE_THROUGH, nullptr);
  if (hf == INVALID_HANDLE_VALUE) return;
  DWORD written = 0;
  BOOL ok = ::WriteFile(hf, data.data(), static_cast<DWORD>(data.size()), &written, nullptr) &&
            written == data.size();
  if (ok) ::FlushFileBuffers(hf);
  ::CloseHandle(hf);
  if (!ok) {
    ::DeleteFileW(tmp_path.c_str());
    return;
  }
  if (!::MoveFileExW(tmp_path.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) {
    ::DeleteFileW(tmp_path.c_str());
  }
}

bool VirtualDisplayManager::restore_physical_override_backup_if_present() {
  std::wstring path = physical_override_backup_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) return false;
  DWORD sz = ::GetFileSize(hf, nullptr);
  if (sz == INVALID_FILE_SIZE || sz == 0 || sz > 64 * 1024) {
    ::CloseHandle(hf);
    ::DeleteFileW(path.c_str());
    return false;
  }
  std::string content(sz, '\0');
  DWORD rd = 0;
  BOOL ok = ::ReadFile(hf, content.data(), sz, &rd, nullptr);
  ::CloseHandle(hf);
  ::DeleteFileW(path.c_str());
  if (!ok || rd == 0) return false;
  content.resize(rd);

  std::istringstream iss(content);
  std::string line;
  if (!std::getline(iss, line) || trim_ascii_copy(line) != "LDQPO1") {
    return false;
  }

  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  (void)query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes);

  bool restored_any = false;
  while (std::getline(iss, line)) {
    line = trim_ascii_copy(line);
    if (line.empty()) continue;
    std::vector<std::string> cols;
    size_t start = 0;
    while (start <= line.size()) {
      size_t tab = line.find('\t', start);
      if (tab == std::string::npos) {
        cols.push_back(line.substr(start));
        break;
      }
      cols.push_back(line.substr(start, tab - start));
      start = tab + 1;
    }
    if (cols.size() < 11) continue;
    const std::string& disp_id = cols[0];
    const bool mode_ov = (std::atoi(cols[1].c_str()) != 0);
    const uint32_t w = static_cast<uint32_t>(std::strtoul(cols[2].c_str(), nullptr, 10));
    const uint32_t h = static_cast<uint32_t>(std::strtoul(cols[3].c_str(), nullptr, 10));
    const uint32_t hz = static_cast<uint32_t>(std::strtoul(cols[4].c_str(), nullptr, 10));
    const uint32_t bpp = static_cast<uint32_t>(std::strtoul(cols[5].c_str(), nullptr, 10));
    const bool dpi_ov = (std::atoi(cols[6].c_str()) != 0);
    LUID adapter{};
    adapter.HighPart = static_cast<LONG>(std::strtol(cols[7].c_str(), nullptr, 10));
    adapter.LowPart = static_cast<DWORD>(std::strtoul(cols[8].c_str(), nullptr, 10));
    UINT32 source_id = static_cast<UINT32>(std::strtoul(cols[9].c_str(), nullptr, 10));
    int32_t dpi_rel = static_cast<int32_t>(std::strtol(cols[10].c_str(), nullptr, 10));

    std::wstring matched_gdi;
    for (const auto& p : paths) {
      std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
      if (is_virtual_display_target(p.targetInfo.adapterId, p.targetInfo.id, gdi)) continue;
      DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
      const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
      if (build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, false) == disp_id) {
        matched_gdi = gdi;
        adapter = p.sourceInfo.adapterId;
        source_id = p.sourceInfo.id;
        break;
      }
    }
    if (dpi_ov && is_default_desktop_active()) {
      ConsoleUserImpersonationGuard imp;
      if (set_source_dpi_scale_rel(adapter, source_id, dpi_rel)) {
        std::printf("[vdd] restored physical display DPI from crash backup (%s rel=%d)\n", disp_id.c_str(), dpi_rel);
        restored_any = true;
      }
    }
    if (mode_ov && !matched_gdi.empty() && w > 0 && h > 0) {
      DEVMODEW dm{};
      dm.dmSize = sizeof(dm);
      dm.dmPelsWidth = w;
      dm.dmPelsHeight = h;
      dm.dmDisplayFrequency = hz > 0 ? hz : 60;
      dm.dmBitsPerPel = bpp > 0 ? bpp : 32;
      if (restore_single_physical_mode(matched_gdi, dm)) {
        std::printf("[vdd] restored physical display mode from crash backup (%s %ux%u@%uHz)\n",
                    disp_id.c_str(), w, h, dm.dmDisplayFrequency);
        restored_any = true;
      }
    }
  }
  std::fflush(stdout);
  return restored_any;
}

std::vector<HostDisplayDescriptor> VirtualDisplayManager::enumerate_displays(bool hide_physical_for_privacy) const {
  std::vector<HostDisplayDescriptor> out;
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return out;
  }

  const bool has_parsec = has_parsec_target_in_paths(paths);
  std::set<std::wstring> seen_gdi;
  int phys_idx = 0;
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (gdi.empty()) continue;
    const bool is_parsec = is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id);
    const bool is_virt = is_parsec || is_non_parsec_virtual_target(p.targetInfo.adapterId, p.targetInfo.id, gdi);
    if (hide_physical_for_privacy && !is_virt) {
      continue;
    }
    std::wstring gdi_lower = gdi;
    std::transform(gdi_lower.begin(), gdi_lower.end(), gdi_lower.begin(), ::towlower);
    if (!seen_gdi.insert(gdi_lower).second) {
      continue;
    }

    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (!::EnumDisplaySettingsW(gdi.c_str(), ENUM_CURRENT_SETTINGS, &dm) ||
        dm.dmPelsWidth == 0 || dm.dmPelsHeight == 0) {
      continue;
    }

    DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
    const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
    if (!is_virt) ++phys_idx;

    const bool use_vdd_id = should_use_canonical_vdd_id(is_parsec, is_virt, has_parsec);
    HostDisplayDescriptor d{};
    d.id = build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, use_vdd_id);
    d.gdi_device = gdi;
    d.name = resolve_friendly_display_name(has_tn ? &tname : nullptr, gdi, is_virt, phys_idx);
    d.is_virtual = is_virt;
    d.is_primary = (dm.dmPosition.x == 0 && dm.dmPosition.y == 0);
    d.pos_x = dm.dmPosition.x;
    d.pos_y = dm.dmPosition.y;
    d.width = dm.dmPelsWidth;
    d.height = dm.dmPelsHeight;
    d.refresh_rate = dm.dmDisplayFrequency > 0 ? dm.dmDisplayFrequency : 60;

    uint32_t cur_dpi = 100;
    query_source_dpi_info(p.sourceInfo.adapterId, p.sourceInfo.id, dm, cur_dpi);
    d.scale_percent = cur_dpi;

    auto ov_it = physical_overrides_.find(d.id);
    if (!is_virt && ov_it != physical_overrides_.end()) {
      d.native_width = ov_it->second.native_width > 0 ? ov_it->second.native_width : d.width;
      d.native_height = ov_it->second.native_height > 0 ? ov_it->second.native_height : d.height;
      d.native_scale_percent = ov_it->second.native_scale_percent > 0 ? ov_it->second.native_scale_percent : d.scale_percent;
    } else {
      d.native_width = d.width;
      d.native_height = d.height;
      d.native_scale_percent = d.scale_percent;
    }

    if (!is_virt) {
      d.modes = enumerate_supported_modes_for_gdi(gdi, d.width, d.height, d.native_width, d.native_height);
    }
    out.push_back(std::move(d));
  }

  // Sort: virtual first, then primary, then left-to-right / top-to-bottom.
  std::stable_sort(out.begin(), out.end(), [](const HostDisplayDescriptor& a, const HostDisplayDescriptor& b) {
    if (a.is_virtual != b.is_virtual) return a.is_virtual && !b.is_virtual;
    if (a.is_primary != b.is_primary) return a.is_primary && !b.is_primary;
    if (a.pos_x != b.pos_x) return a.pos_x < b.pos_x;
    return a.pos_y < b.pos_y;
  });

  // Disambiguate duplicate display names (e.g. identical monitor models or multiple virtual displays).
  std::map<std::string, int> name_counts;
  for (const auto& d : out) {
    name_counts[d.name]++;
  }
  std::map<std::string, int> name_seen;
  for (auto& d : out) {
    if (name_counts[d.name] > 1) {
      int idx = ++name_seen[d.name];
      d.name += " (" + std::to_string(idx) + ")";
    }
  }
  return out;
}

bool VirtualDisplayManager::has_fallback_virtual_display() const {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    for (const auto& p : paths) {
      std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
      if (is_non_parsec_virtual_target(p.targetInfo.adapterId, p.targetInfo.id, gdi)) {
        return true;
      }
    }
  }
  DISPLAY_DEVICEW dd{};
  dd.cb = sizeof(dd);
  for (DWORD idx = 0; ::EnumDisplayDevicesW(nullptr, idx, &dd, 0); ++idx) {
    if ((dd.StateFlags & DISPLAY_DEVICE_ATTACHED_TO_DESKTOP) != 0 &&
        is_gdi_device_mtt_vdd(dd.DeviceName)) {
      return true;
    }
    dd = {};
    dd.cb = sizeof(dd);
  }
  return false;
}

bool VirtualDisplayManager::resolve_display_gdi(
    const std::string& display_id,
    std::wstring& out_gdi,
    bool* out_is_virtual) const {
  out_gdi.clear();
  if (out_is_virtual) *out_is_virtual = false;
  if (display_id.empty()) return false;
  if (display_id == "vdd") {
    if (vdd_index_ >= 0 && !vdd_gdi_device_.empty()) {
      out_gdi = vdd_gdi_device_;
      if (out_is_virtual) *out_is_virtual = true;
      return true;
    }
  }
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    return false;
  }
  const bool has_parsec = has_parsec_target_in_paths(paths);
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (gdi.empty()) continue;
    const bool is_parsec = is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id);
    const bool is_virt = is_parsec || is_non_parsec_virtual_target(p.targetInfo.adapterId, p.targetInfo.id, gdi);
    DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
    const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
    const bool use_vdd_id = should_use_canonical_vdd_id(is_parsec, is_virt, has_parsec);
    std::string id = build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, use_vdd_id);
    if (id == display_id) {
      out_gdi = gdi;
      if (out_is_virtual) *out_is_virtual = is_virt;
      return true;
    }
  }
  return false;
}

std::string VirtualDisplayManager::resolve_display_id_for_gdi(const std::wstring& gdi_device) const {
  if (gdi_device.empty()) return {};
  if (vdd_index_ >= 0 && !vdd_gdi_device_.empty() && _wcsicmp(gdi_device.c_str(), vdd_gdi_device_.c_str()) == 0) {
    return "vdd";
  }
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
    return {};
  }
  const bool has_parsec = has_parsec_target_in_paths(paths);
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (_wcsicmp(gdi.c_str(), gdi_device.c_str()) == 0) {
      const bool is_parsec = is_parsec_target(p.targetInfo.adapterId, p.targetInfo.id);
      const bool is_virt = is_parsec || is_non_parsec_virtual_target(p.targetInfo.adapterId, p.targetInfo.id, gdi);
      DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
      const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
      const bool use_vdd_id = should_use_canonical_vdd_id(is_parsec, is_virt, has_parsec);
      return build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, use_vdd_id);
    }
  }
  return {};
}

bool VirtualDisplayManager::apply_physical_display_mode(
    const std::string& display_id,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps,
    std::wstring& out_gdi,
    bool* out_changed) {
  if (out_changed) *out_changed = false;
  out_gdi.clear();
  if (display_id.empty() || display_id == "vdd") return false;
  sync_to_active_desktop();

  bool is_virt = false;
  std::wstring gdi;
  if (!resolve_display_gdi(display_id, gdi, &is_virt) || is_virt || gdi.empty()) {
    return false;
  }
  out_gdi = gdi;

  // 0x0 => keep or restore original physical resolution.
  if (req_w == 0 || req_h == 0) {
    auto it = physical_overrides_.find(display_id);
    if (it != physical_overrides_.end() && it->second.mode_overridden) {
      bool ok = restore_single_physical_mode(gdi, it->second.saved_dm);
      std::printf("[vdd] restored physical display %s (%ls) to original %lux%lu@%luHz (ok=%d)\n",
                  display_id.c_str(), gdi.c_str(),
                  it->second.saved_dm.dmPelsWidth, it->second.saved_dm.dmPelsHeight,
                  it->second.saved_dm.dmDisplayFrequency, ok ? 1 : 0);
      std::fflush(stdout);
      it->second.mode_overridden = false;
      if (!it->second.dpi_overridden) {
        physical_overrides_.erase(it);
      }
      persist_physical_override_backup();
      if (out_changed) *out_changed = true;
    }
    return true;
  }

  DEVMODEW cur{};
  cur.dmSize = sizeof(cur);
  if (!::EnumDisplaySettingsW(gdi.c_str(), ENUM_CURRENT_SETTINGS, &cur) ||
      cur.dmPelsWidth == 0 || cur.dmPelsHeight == 0) {
    return false;
  }

  DEVMODEW best_dm{};
  bool found_exact = false;
  choose_best_display_mode_for_device(gdi.c_str(), req_w, req_h, req_fps, best_dm, found_exact);
  if (best_dm.dmPelsWidth == 0 || best_dm.dmPelsHeight == 0) {
    return false;
  }

  if (cur.dmPelsWidth == best_dm.dmPelsWidth && cur.dmPelsHeight == best_dm.dmPelsHeight) {
    return true;
  }

  // Record original native state before first modification.
  auto& ov = physical_overrides_[display_id];
  if (ov.display_id.empty()) {
    ov.display_id = display_id;
    ov.gdi_device = gdi;
    ov.saved_dm = cur;
    ov.native_width = cur.dmPelsWidth;
    ov.native_height = cur.dmPelsHeight;
    // Also snapshot current native scale percent for display list reporting.
    std::vector<DISPLAYCONFIG_PATH_INFO> paths;
    std::vector<DISPLAYCONFIG_MODE_INFO> modes;
    if (query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes)) {
      for (const auto& p : paths) {
        if (_wcsicmp(query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id).c_str(), gdi.c_str()) == 0) {
          uint32_t pct = 100;
          query_source_dpi_info(p.sourceInfo.adapterId, p.sourceInfo.id, cur, pct);
          ov.native_scale_percent = pct;
          break;
        }
      }
    }
  } else {
    ov.gdi_device = gdi;
    if (!ov.mode_overridden) {
      ov.saved_dm = cur;
      if (ov.native_width == 0 || ov.native_height == 0) {
        ov.native_width = cur.dmPelsWidth;
        ov.native_height = cur.dmPelsHeight;
      }
    }
  }

  ov.mode_overridden = true;
  persist_physical_override_backup();

  DEVMODEW desired = best_dm;
  desired.dmSize = sizeof(desired);
  desired.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
  LONG rc = ::ChangeDisplaySettingsExW(gdi.c_str(), &desired, nullptr, 0, nullptr);
  if (rc != DISP_CHANGE_SUCCESSFUL) {
    std::fprintf(stderr, "[vdd] physical mode ChangeDisplaySettingsExW(%ls %lux%lu) rc=%ld, trying CCD\n",
                 gdi.c_str(), desired.dmPelsWidth, desired.dmPelsHeight, rc);
    if (!apply_physical_mode_via_ccd_for_gdi(gdi, desired.dmPelsWidth, desired.dmPelsHeight)) {
      if (!ov.dpi_overridden) {
        physical_overrides_.erase(display_id);
      } else {
        ov.mode_overridden = false;
      }
      persist_physical_override_backup();
      return false;
    }
  } else {
    mark_topology_changed_now();
  }

  for (int i = 0; i < 10; ++i) {
    DEVMODEW chk{};
    chk.dmSize = sizeof(chk);
    if (::EnumDisplaySettingsW(gdi.c_str(), ENUM_CURRENT_SETTINGS, &chk) &&
        chk.dmPelsWidth == desired.dmPelsWidth &&
        chk.dmPelsHeight == desired.dmPelsHeight) {
      break;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(40));
  }

  DEVMODEW final_dm{};
  final_dm.dmSize = sizeof(final_dm);
  if (::EnumDisplaySettingsW(gdi.c_str(), ENUM_CURRENT_SETTINGS, &final_dm)) {
    const bool back_to_orig =
        (final_dm.dmPelsWidth == ov.saved_dm.dmPelsWidth && final_dm.dmPelsHeight == ov.saved_dm.dmPelsHeight);
    if (back_to_orig) {
      ov.mode_overridden = false;
      if (!ov.dpi_overridden) {
        physical_overrides_.erase(display_id);
      }
      persist_physical_override_backup();
    }
    std::printf("[vdd] physical display %s (%ls) mode -> %lux%lu@%luHz (native=%lux%lu)\n",
                display_id.c_str(), gdi.c_str(),
                final_dm.dmPelsWidth, final_dm.dmPelsHeight, final_dm.dmDisplayFrequency,
                ov.saved_dm.dmPelsWidth, ov.saved_dm.dmPelsHeight);
    std::fflush(stdout);
    if (out_changed) *out_changed = true;
    return true;
  }
  return false;
}

bool VirtualDisplayManager::apply_physical_display_scale(const std::string& display_id, uint32_t scale_percent) {
  if (display_id.empty() || display_id == "vdd") return false;
  if (!is_default_desktop_active()) return false;
  sync_to_active_desktop();

  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes) || paths.empty()) {
    return false;
  }

  const DISPLAYCONFIG_PATH_INFO* target_path = nullptr;
  std::wstring matched_gdi;
  for (const auto& p : paths) {
    std::wstring gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
    if (is_virtual_display_target(p.targetInfo.adapterId, p.targetInfo.id, gdi)) continue;
    DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
    const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
    if (build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, false) == display_id) {
      target_path = &p;
      matched_gdi = gdi;
      break;
    }
  }
  if (!target_path) return false;

  if (scale_percent == 0) {
    auto it = physical_overrides_.find(display_id);
    if (it != physical_overrides_.end() && it->second.dpi_overridden) {
      ConsoleUserImpersonationGuard imp;
      if (set_source_dpi_scale_rel(target_path->sourceInfo.adapterId, target_path->sourceInfo.id, it->second.saved_dpi_rel)) {
        std::printf("[vdd] restored physical display DPI %s (%ls rel=%d)\n",
                    display_id.c_str(), matched_gdi.c_str(), it->second.saved_dpi_rel);
        std::fflush(stdout);
      }
      it->second.dpi_overridden = false;
      if (!it->second.mode_overridden) {
        physical_overrides_.erase(it);
      }
      persist_physical_override_backup();
    }
    return true;
  }

  const uint32_t target_pct = std::clamp<uint32_t>(scale_percent, 100, 300);
  ConsoleUserImpersonationGuard imp;
  DisplayConfigSourceDpiScaleGet cur{};
  cur.header.type = static_cast<DISPLAYCONFIG_DEVICE_INFO_TYPE>(kDisplayConfigDeviceInfoGetDpiScale);
  cur.header.size = sizeof(cur);
  cur.header.adapterId = target_path->sourceInfo.adapterId;
  cur.header.id = target_path->sourceInfo.id;
  if (::DisplayConfigGetDeviceInfo(&cur.header) != ERROR_SUCCESS) {
    std::fprintf(stderr, "[vdd] DisplayConfigGetDeviceInfo(DPI) failed for physical %ls\n", matched_gdi.c_str());
    return false;
  }

  const int32_t want_rel = compute_dpi_scale_rel(cur.minScaleRel, cur.maxScaleRel, target_pct);
  if (want_rel == cur.curScaleRel) {
    return true;
  }

  auto& ov = physical_overrides_[display_id];
  if (ov.display_id.empty()) {
    ov.display_id = display_id;
    ov.gdi_device = matched_gdi;
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (!matched_gdi.empty() && ::EnumDisplaySettingsW(matched_gdi.c_str(), ENUM_CURRENT_SETTINGS, &dm)) {
      ov.saved_dm = dm;
      ov.native_width = dm.dmPelsWidth;
      ov.native_height = dm.dmPelsHeight;
    }
  }
  if (!ov.dpi_overridden) {
    ov.saved_adapter = target_path->sourceInfo.adapterId;
    ov.saved_source_id = target_path->sourceInfo.id;
    ov.saved_dpi_rel = cur.curScaleRel;
    const int count = static_cast<int>(sizeof(kWinDpiVals) / sizeof(kWinDpiVals[0]));
    const int rec_idx = std::max(0, static_cast<int>(-cur.minScaleRel));
    const int cur_idx = std::clamp(rec_idx + static_cast<int>(cur.curScaleRel), 0, count - 1);
    ov.native_scale_percent = kWinDpiVals[cur_idx];
    ov.dpi_overridden = true;
    persist_physical_override_backup();
  }

  if (!set_source_dpi_scale_rel(target_path->sourceInfo.adapterId, target_path->sourceInfo.id, want_rel)) {
    std::fprintf(stderr, "[vdd] DisplayConfigSetDeviceInfo(DPI=%u%% rel=%d) failed on physical %ls\n",
                 target_pct, want_rel, matched_gdi.c_str());
    return false;
  }
  std::printf("[vdd] applied physical display scale %u%% (rel=%d, id=%s dev=%ls)\n",
              target_pct, want_rel, display_id.c_str(), matched_gdi.c_str());
  std::fflush(stdout);
  return true;
}

void VirtualDisplayManager::restore_all_physical_overrides() {
  if (physical_overrides_.empty()) {
    return;
  }
  auto overrides = physical_overrides_;
  physical_overrides_.clear();
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  (void)query_display_config_paths(QDC_ONLY_ACTIVE_PATHS, paths, modes);

  for (const auto& kv : overrides) {
    const auto& ov = kv.second;
    std::wstring gdi = ov.gdi_device;
    LUID adapter = ov.saved_adapter;
    UINT32 source_id = ov.saved_source_id;
    for (const auto& p : paths) {
      std::wstring live_gdi = query_gdi_source_name(p.sourceInfo.adapterId, p.sourceInfo.id);
      if (is_virtual_display_target(p.targetInfo.adapterId, p.targetInfo.id, live_gdi)) continue;
      DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
      const bool has_tn = query_target_device_name_info(p.targetInfo.adapterId, p.targetInfo.id, tname);
      if (build_stable_display_id_from_path(p, has_tn ? &tname : nullptr, false) == ov.display_id) {
        if (!live_gdi.empty()) gdi = live_gdi;
        adapter = p.sourceInfo.adapterId;
        source_id = p.sourceInfo.id;
        break;
      }
    }
    if (ov.dpi_overridden && is_default_desktop_active()) {
      ConsoleUserImpersonationGuard imp;
      if (set_source_dpi_scale_rel(adapter, source_id, ov.saved_dpi_rel)) {
        std::printf("[vdd] restored physical display DPI %s (rel=%d)\n", ov.display_id.c_str(), ov.saved_dpi_rel);
      }
    }
    if (ov.mode_overridden && !gdi.empty()) {
      if (restore_single_physical_mode(gdi, ov.saved_dm)) {
        std::printf("[vdd] restored physical display mode %s (%ls %lux%lu@%luHz)\n",
                    ov.display_id.c_str(), gdi.c_str(),
                    ov.saved_dm.dmPelsWidth, ov.saved_dm.dmPelsHeight, ov.saved_dm.dmDisplayFrequency);
      }
    }
  }
  std::fflush(stdout);
  persist_physical_override_backup();
}

}  // namespace ldq
