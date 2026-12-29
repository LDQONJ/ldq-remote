#include "stream_protocol.hpp"
#include "rdp_ax_host.hpp"
#include "shortcut_interceptor.hpp"
#include "viewer_log.hpp"

#include <dwmapi.h>
#include <windowsx.h>

#include <algorithm>
#include <atomic>
#include <cstring>

namespace ldq_viewer {

namespace {

using FnDwmRegisterThumbnail = HRESULT(WINAPI*)(HWND, HWND, PHTHUMBNAIL);
using FnDwmUnregisterThumbnail = HRESULT(WINAPI*)(HTHUMBNAIL);
using FnDwmUpdateThumbnailProperties = HRESULT(WINAPI*)(HTHUMBNAIL, const DWM_THUMBNAIL_PROPERTIES*);

struct DwmThumbApi {
  HMODULE mod = nullptr;
  FnDwmRegisterThumbnail registerThumb = nullptr;
  FnDwmUnregisterThumbnail unregisterThumb = nullptr;
  FnDwmUpdateThumbnailProperties updateThumb = nullptr;
  bool loaded = false;
};

const DwmThumbApi& getDwmThumbApi() {
  static const DwmThumbApi api = []() {
    DwmThumbApi out{};
    out.mod = LoadLibraryW(L"dwmapi.dll");
    if (out.mod) {
      out.registerThumb = reinterpret_cast<FnDwmRegisterThumbnail>(GetProcAddress(out.mod, "DwmRegisterThumbnail"));
      out.unregisterThumb = reinterpret_cast<FnDwmUnregisterThumbnail>(GetProcAddress(out.mod, "DwmUnregisterThumbnail"));
      out.updateThumb = reinterpret_cast<FnDwmUpdateThumbnailProperties>(GetProcAddress(out.mod, "DwmUpdateThumbnailProperties"));
      out.loaded = (out.registerThumb && out.unregisterThumb && out.updateThumb);
    }
    return out;
  }();
  return api;
}

bool rectsEqual(const RECT& a, const RECT& b) {
  return a.left == b.left && a.top == b.top && a.right == b.right && a.bottom == b.bottom;
}

const wchar_t* const kWrapWndClassName = L"LDQRdpWrapWnd";

// Verified directly from C:\Windows\System32\mstscax.dll TypeLib.
const CLSID kClsidMsRdpClient10NS = {0xa0c63c30, 0xf08d, 0x4ab4, {0x90, 0x7c, 0x34, 0x90, 0x5d, 0x77, 0x0c, 0x7d}};
const CLSID kClsidMsRdpClient9NS  = {0x8b918b82, 0x7985, 0x4c24, {0x89, 0xdf, 0xc3, 0x3a, 0xd2, 0xbb, 0xfb, 0xcd}};
const CLSID kClsidMsRdpClient8NS  = {0xa3bc03a0, 0x041d, 0x42e3, {0xad, 0x22, 0x88, 0x2b, 0x78, 0x65, 0xc9, 0xc5}};
const CLSID kClsidMsRdpClient7NS  = {0x54d38bf7, 0xb1ef, 0x4479, {0x96, 0x74, 0x1b, 0xd6, 0xea, 0x46, 0x52, 0x58}};

const IID kDiidIMsTscAxEvents             = {0x336d5562, 0xefa8, 0x482e, {0x8c, 0xb3, 0xc5, 0xc0, 0xfc, 0x7a, 0x7d, 0xb6}};
const IID kIidIMsRdpClientNonScriptable   = {0x2f079c4c, 0x87b2, 0x4afd, {0x97, 0xab, 0x20, 0xcd, 0xb4, 0x30, 0x38, 0xae}};
const IID kIidIMsRdpClientNonScriptable3  = {0xb3378d90, 0x0728, 0x45c7, {0x8e, 0xd7, 0xb6, 0x15, 0x9f, 0xb9, 0x22, 0x19}};
const IID kIidIMsRdpClientNonScriptable4  = {0xf50fa8aa, 0x1c7d, 0x4f59, {0xb1, 0x5c, 0xa9, 0x0c, 0xac, 0xae, 0x1f, 0xcb}};
const IID kIidIMsRdpClientNonScriptable5  = {0x4f6996d5, 0xd7b1, 0x412c, {0xb0, 0xff, 0x06, 0x37, 0x18, 0x56, 0x69, 0x07}};
const IID kIidIMsRdpExtendedSettings      = {0x302d8188, 0x0052, 0x4807, {0x80, 0x6a, 0x36, 0x2b, 0x62, 0x8f, 0x9a, 0xc5}};

// Invoke helper over raw 64-bit COM vtable byte offset verified from mstscax.dll TypeLib.
template <typename Ret, typename... Args>
inline Ret vtableCall(void* obj, size_t byteOffset, Args... args) {
  auto** vtbl = *reinterpret_cast<void***>(obj);
  using Fn = Ret(STDMETHODCALLTYPE*)(void*, Args...);
  auto fn = reinterpret_cast<Fn>(vtbl[byteOffset / sizeof(void*)]);
  return fn(obj, args...);
}

inline HRESULT dispPutBstr(IDispatch* disp, DISPID id, const std::wstring& val) {
  if (!disp) return E_POINTER;
  BSTR bstr = SysAllocString(val.c_str());
  if (!bstr && !val.empty()) return E_OUTOFMEMORY;
  VARIANT v{};
  VariantInit(&v);
  v.vt = VT_BSTR;
  v.bstrVal = bstr;
  DISPID named = DISPID_PROPERTYPUT;
  DISPPARAMS dp{};
  dp.rgvarg = &v;
  dp.cArgs = 1;
  dp.rgdispidNamedArgs = &named;
  dp.cNamedArgs = 1;
  HRESULT hr = disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYPUT, &dp, nullptr, nullptr, nullptr);
  VariantClear(&v);
  return hr;
}

inline HRESULT dispPutI4(IDispatch* disp, DISPID id, long val) {
  if (!disp) return E_POINTER;
  VARIANT v{};
  VariantInit(&v);
  v.vt = VT_I4;
  v.lVal = val;
  DISPID named = DISPID_PROPERTYPUT;
  DISPPARAMS dp{};
  dp.rgvarg = &v;
  dp.cArgs = 1;
  dp.rgdispidNamedArgs = &named;
  dp.cNamedArgs = 1;
  return disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYPUT, &dp, nullptr, nullptr, nullptr);
}

inline HRESULT dispPutBool(IDispatch* disp, DISPID id, bool val) {
  if (!disp) return E_POINTER;
  VARIANT v{};
  VariantInit(&v);
  v.vt = VT_BOOL;
  v.boolVal = val ? VARIANT_TRUE : VARIANT_FALSE;
  DISPID named = DISPID_PROPERTYPUT;
  DISPPARAMS dp{};
  dp.rgvarg = &v;
  dp.cArgs = 1;
  dp.rgdispidNamedArgs = &named;
  dp.cNamedArgs = 1;
  return disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYPUT, &dp, nullptr, nullptr, nullptr);
}

inline HRESULT dispGetDispatch(IDispatch* disp, DISPID id, IDispatch** out) {
  if (!disp || !out) return E_POINTER;
  *out = nullptr;
  DISPPARAMS dp{};
  VARIANT res{};
  VariantInit(&res);
  HRESULT hr = disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYGET, &dp, &res, nullptr, nullptr);
  if (SUCCEEDED(hr)) {
    if (res.vt == VT_DISPATCH && res.pdispVal) {
      *out = res.pdispVal;
      (*out)->AddRef();
    } else {
      hr = E_NOINTERFACE;
    }
  }
  VariantClear(&res);
  return hr;
}

inline long dispGetI2OrI4(IDispatch* disp, DISPID id, long fallback = 0) {
  if (!disp) return fallback;
  DISPPARAMS dp{};
  VARIANT res{};
  VariantInit(&res);
  HRESULT hr = disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_PROPERTYGET, &dp, &res, nullptr, nullptr);
  long out = fallback;
  if (SUCCEEDED(hr)) {
    if (res.vt == VT_I2) out = res.iVal;
    else if (res.vt == VT_I4) out = res.lVal;
    else if (res.vt == VT_BOOL) out = (res.boolVal != VARIANT_FALSE) ? 1 : 0;
  }
  VariantClear(&res);
  return out;
}

inline HRESULT dispCall0(IDispatch* disp, DISPID id) {
  if (!disp) return E_POINTER;
  DISPPARAMS dp{};
  return disp->Invoke(id, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_METHOD, &dp, nullptr, nullptr, nullptr);
}

inline HRESULT extPutUint(IUnknown* unk, const wchar_t* propName, uint32_t val) {
  if (!unk) return E_POINTER;
  void* ext = nullptr;
  HRESULT hr = unk->QueryInterface(kIidIMsRdpExtendedSettings, &ext);
  if (FAILED(hr) || !ext) return hr;
  BSTR name = SysAllocString(propName);
  VARIANT v{};
  VariantInit(&v);
  v.vt = VT_UI4;
  v.ulVal = val;
  // IMsRdpExtendedSettings::put_Property at vtable offset 24
  hr = vtableCall<HRESULT>(ext, 24, name, &v);
  SysFreeString(name);
  reinterpret_cast<IUnknown*>(ext)->Release();
  return hr;
}

}  // namespace

class RdpAxHost::ContainerSite final
    : public IOleClientSite,
      public IOleInPlaceSite,
      public IOleInPlaceFrame {
 public:
  explicit ContainerSite(HWND hostHwnd) : hostHwnd_(hostHwnd) {}

  void setWindow(HWND hwnd) { hostHwnd_ = hwnd; }
  void setViewportRect(const RECT& rc) { viewportRect_ = rc; }

  // IUnknown
  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_IOleClientSite)) {
      *ppv = static_cast<IOleClientSite*>(this);
    } else if (IsEqualIID(riid, IID_IOleWindow) || IsEqualIID(riid, IID_IOleInPlaceSite)) {
      *ppv = static_cast<IOleInPlaceSite*>(this);
    } else if (IsEqualIID(riid, IID_IOleInPlaceUIWindow) || IsEqualIID(riid, IID_IOleInPlaceFrame)) {
      *ppv = static_cast<IOleInPlaceFrame*>(this);
    } else {
      *ppv = nullptr;
      return E_NOINTERFACE;
    }
    AddRef();
    return S_OK;
  }

  ULONG STDMETHODCALLTYPE AddRef() override { return ++ref_; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG c = --ref_;
    if (c == 0) delete this;
    return c;
  }

  // IOleClientSite
  HRESULT STDMETHODCALLTYPE SaveObject() override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetMoniker(DWORD, DWORD, IMoniker**) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetContainer(IOleContainer** ppContainer) override {
    if (ppContainer) *ppContainer = nullptr;
    return E_NOINTERFACE;
  }
  HRESULT STDMETHODCALLTYPE ShowObject() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnShowWindow(BOOL) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE RequestNewObjectLayout() override { return E_NOTIMPL; }

  // IOleWindow (for IOleInPlaceSite & IOleInPlaceFrame; distinct unambiguous override)
  HRESULT STDMETHODCALLTYPE GetWindow(HWND* phwnd) override {
    if (!phwnd) return E_POINTER;
    *phwnd = hostHwnd_;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE ContextSensitiveHelp(BOOL) override { return E_NOTIMPL; }

  // IOleInPlaceSite
  HRESULT STDMETHODCALLTYPE CanInPlaceActivate() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnInPlaceActivate() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnUIActivate() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE GetWindowContext(
      IOleInPlaceFrame** ppFrame,
      IOleInPlaceUIWindow** ppDoc,
      LPRECT lprcPosRect,
      LPRECT lprcClipRect,
      LPOLEINPLACEFRAMEINFO lpFrameInfo) override {
    if (ppFrame) {
      *ppFrame = static_cast<IOleInPlaceFrame*>(this);
      (*ppFrame)->AddRef();
    }
    if (ppDoc) *ppDoc = nullptr;
    RECT rc = viewportRect_;
    if (rc.right <= rc.left || rc.bottom <= rc.top) {
      GetClientRect(hostHwnd_, &rc);
    }
    if (lprcPosRect) *lprcPosRect = rc;
    if (lprcClipRect) *lprcClipRect = rc;
    if (lpFrameInfo) {
      lpFrameInfo->cb = sizeof(OLEINPLACEFRAMEINFO);
      lpFrameInfo->fMDIApp = FALSE;
      lpFrameInfo->hwndFrame = hostHwnd_;
      lpFrameInfo->haccel = nullptr;
      lpFrameInfo->cAccelEntries = 0;
    }
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE Scroll(SIZE) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE OnUIDeactivate(BOOL) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnInPlaceDeactivate() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE DiscardUndoState() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE DeactivateAndUndo() override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnPosRectChange(LPCRECT) override { return S_OK; }

  // IOleInPlaceUIWindow / IOleInPlaceFrame
  HRESULT STDMETHODCALLTYPE GetBorder(LPRECT) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE RequestBorderSpace(LPCBORDERWIDTHS) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetBorderSpace(LPCBORDERWIDTHS) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE SetActiveObject(IOleInPlaceActiveObject*, LPCOLESTR) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE InsertMenus(HMENU, LPOLEMENUGROUPWIDTHS) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE SetMenu(HMENU, HOLEMENU, HWND) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE RemoveMenus(HMENU) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE SetStatusText(LPCOLESTR) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE EnableModeless(BOOL) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE TranslateAccelerator(LPMSG, WORD) override { return S_FALSE; }

 private:
  ~ContainerSite() = default;
  std::atomic<ULONG> ref_{1};
  HWND hostHwnd_ = nullptr;
  RECT viewportRect_{};
};

class RdpAxHost::EventSink final : public IDispatch {
 public:
  explicit EventSink(RdpAxHost* owner) : owner_(owner) {}

  void detachOwner() { owner_ = nullptr; }

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_IDispatch) || IsEqualIID(riid, kDiidIMsTscAxEvents)) {
      *ppv = static_cast<IDispatch*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  ULONG STDMETHODCALLTYPE AddRef() override { return ++ref_; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG c = --ref_;
    if (c == 0) delete this;
    return c;
  }

  HRESULT STDMETHODCALLTYPE GetTypeInfoCount(UINT* pctinfo) override {
    if (pctinfo) *pctinfo = 0;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetTypeInfo(UINT, LCID, ITypeInfo**) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetIDsOfNames(REFIID, LPOLESTR*, UINT, LCID, DISPID*) override { return E_NOTIMPL; }

  HRESULT STDMETHODCALLTYPE Invoke(
      DISPID dispIdMember,
      REFIID,
      LCID,
      WORD,
      DISPPARAMS* pDispParams,
      VARIANT*,
      EXCEPINFO*,
      UINT*) override {
    if (!owner_ || owner_->destroying_) return S_OK;
    const auto& cb = owner_->callbacks_;
    switch (dispIdMember) {
      case 1:  // OnConnecting
        logViewer("[rdp] OnConnecting");
        owner_->autoReconnecting_ = false;
        if (cb.onConnecting) cb.onConnecting();
        break;
      case 2:  // OnConnected
        logViewer("[rdp] OnConnected");
        owner_->autoReconnecting_ = false;
        owner_->syncThreadModifierKeyState("on_connected");
        if (cb.onConnected) cb.onConnected();
        break;
      case 3:  // OnLoginComplete
        logViewer("[rdp] OnLoginComplete");
        owner_->autoReconnecting_ = false;
        owner_->syncThreadModifierKeyState("on_login_complete");
        if (cb.onLoginComplete) cb.onLoginComplete();
        break;
      case 4: {  // OnDisconnected(long discReason)
        int reason = 0;
        if (pDispParams && pDispParams->cArgs >= 1) {
          reason = pDispParams->rgvarg[0].lVal;
        }
        owner_->autoReconnecting_ = false;
        logViewer("[rdp] OnDisconnected reason=%d pendingConnect=%d", reason, owner_->pendingConnect_ ? 1 : 0);
        if (owner_->pendingConnect_) {
          owner_->pendingConnect_ = false;
          std::string errOut;
          if (owner_->configureControlBeforeConnect(owner_->cfg_, errOut)) {
            owner_->syncViewportToParent();
            HRESULT hc = dispCall0(owner_->rdpDisp_, 30);  // Connect()
            logViewer("[rdp] pendingConnect Connect() hr=0x%08lX", static_cast<unsigned long>(hc));
            if (SUCCEEDED(hc)) {
              if (cb.onConnecting) cb.onConnecting();
              break;
            }
          }
        }
        if (cb.onDisconnected) {
          cb.onDisconnected(reason, owner_->describeDisconnectReason(reason));
        }
        break;
      }
      case 8:  // OnRequestGoFullScreen
        if (cb.onRequestFullscreen) cb.onRequestFullscreen();
        break;
      case 9:  // OnRequestLeaveFullScreen
        if (cb.onRequestLeaveFullscreen) cb.onRequestLeaveFullscreen();
        break;
      case 10: {  // OnFatalError(long errorCode)
        int code = 0;
        if (pDispParams && pDispParams->cArgs >= 1) {
          code = pDispParams->rgvarg[0].lVal;
        }
        if (cb.onFatalError) cb.onFatalError(code);
        break;
      }
      case 12: {  // OnRemoteDesktopSizeChange(long width, long height)
        if (pDispParams && pDispParams->cArgs >= 2) {
          int w = pDispParams->rgvarg[1].lVal;
          int h = pDispParams->rgvarg[0].lVal;
          if (w > 0 && h > 0) {
            owner_->desktopWidth_ = w;
            owner_->desktopHeight_ = h;
            owner_->syncViewportToParent();
            if (cb.onRemoteSizeChanged) cb.onRemoteSizeChanged(w, h);
          }
        }
        break;
      }
      case 15: {  // OnConfirmClose(VARIANT_BOOL* pfAllowClose)
        if (pDispParams && pDispParams->cArgs >= 1 && (pDispParams->rgvarg[0].vt & VT_BYREF) && pDispParams->rgvarg[0].pboolVal) {
          *pDispParams->rgvarg[0].pboolVal = VARIANT_TRUE;
        }
        break;
      }
      case 17: {  // OnAutoReconnecting(reason, attemptCount, pContinueStatus)
        int attempt = 1;
        long reason = 0;
        if (pDispParams && pDispParams->cArgs >= 3) {
          reason = pDispParams->rgvarg[2].lVal;
          attempt = pDispParams->rgvarg[1].lVal;
          if ((pDispParams->rgvarg[0].vt & VT_BYREF) && pDispParams->rgvarg[0].plVal) {
            *pDispParams->rgvarg[0].plVal = 0;  // autoReconnectContinueAutomatic
          }
        } else if (pDispParams && pDispParams->cArgs >= 2) {
          attempt = pDispParams->rgvarg[1].lVal;
        }
        owner_->autoReconnecting_ = true;
        logViewer("[rdp] OnAutoReconnecting attempt=%d reason=%ld", attempt, reason);
        if (cb.onAutoReconnecting) cb.onAutoReconnecting(attempt, 20);
        break;
      }
      case 33:  // OnAutoReconnected
        owner_->autoReconnecting_ = false;
        logViewer("[rdp] OnAutoReconnected");
        owner_->syncThreadModifierKeyState("on_auto_reconnected");
        if (cb.onAutoReconnected) cb.onAutoReconnected();
        break;
      case 34: {  // OnAutoReconnecting2(reason, networkAvailable, attemptCount, maxAttemptCount)
        int attempt = 1, maxAttempt = 20;
        long reason = 0;
        BOOL netAvail = TRUE;
        if (pDispParams && pDispParams->cArgs >= 4) {
          reason = pDispParams->rgvarg[3].lVal;
          netAvail = pDispParams->rgvarg[2].boolVal;
          attempt = pDispParams->rgvarg[1].lVal;
          maxAttempt = pDispParams->rgvarg[0].lVal;
        }
        owner_->autoReconnecting_ = true;
        logViewer("[rdp] OnAutoReconnecting2 attempt=%d/%d reason=%ld net=%d", attempt, maxAttempt, reason, netAvail ? 1 : 0);
        if (cb.onAutoReconnecting) cb.onAutoReconnecting(attempt, maxAttempt);
        break;
      }
      default:
        break;
    }
    return S_OK;
  }

 private:
  ~EventSink() = default;
  std::atomic<ULONG> ref_{1};
  RdpAxHost* owner_ = nullptr;
};

RdpAxHost::~RdpAxHost() {
  disconnectAndDestroy();
}

bool RdpAxHost::createAndConnect(HWND parentHwnd, const ViewerConfig& cfg, RdpHostCallbacks callbacks, std::string& errOut) {
  hostHwnd_ = parentHwnd;
  cfg_ = cfg;
  callbacks_ = std::move(callbacks);
  destroying_ = false;

  const CLSID* clsids[] = {
      &kClsidMsRdpClient10NS,
      &kClsidMsRdpClient9NS,
      &kClsidMsRdpClient8NS,
      &kClsidMsRdpClient7NS,
  };

  HRESULT hr = E_FAIL;
  for (const CLSID* clsid : clsids) {
    hr = CoCreateInstance(*clsid, nullptr, CLSCTX_INPROC_SERVER, IID_IOleObject, reinterpret_cast<void**>(&oleObj_));
    if (SUCCEEDED(hr) && oleObj_) break;
  }
  if (FAILED(hr) || !oleObj_) {
    errOut = "无法实例化系统 RDP 控件 (mstscax.dll)";
    return false;
  }

  RECT clientRc{};
  GetClientRect(hostHwnd_, &clientRc);
  const int clientW = std::max<int>(1, clientRc.right - clientRc.left);
  const int clientH = std::max<int>(1, clientRc.bottom - clientRc.top);
  smartSizing_ = stream::shouldUseRdpSmartSizing(cfg_.width, cfg_.height, cfg_.dynamicResolution);
  const int initDesktopW = (cfg_.width > 0) ? cfg_.width : clientW;
  const int initDesktopH = (cfg_.height > 0) ? cfg_.height : clientH;
  const stream::AspectFitRect initFit = stream::computeRdpViewportRect(
      clientW, clientH, initDesktopW, initDesktopH, smartSizing_);
  const stream::AspectFitRect initBounds = stream::computeRdpActiveXBounds(
      initFit, initDesktopW, initDesktopH, smartSizing_);
  if (!ensureWrapWindow(initBounds.w, initBounds.h)) {
    errOut = "创建 RDP 容器子窗口失败";
    disconnectAndDestroy();
    return false;
  }
  SetWindowPos(wrapHwnd_, nullptr, initBounds.x, initBounds.y, initBounds.w, initBounds.h,
               SWP_NOZORDER | SWP_NOACTIVATE | SWP_SHOWWINDOW);

  site_ = new ContainerSite(wrapHwnd_);
  hr = oleObj_->SetClientSite(static_cast<IOleClientSite*>(site_));
  if (FAILED(hr)) {
    errOut = "设置 ActiveX ClientSite 失败";
    disconnectAndDestroy();
    return false;
  }
  OleSetContainedObject(oleObj_, TRUE);

  oleObj_->QueryInterface(IID_IDispatch, reinterpret_cast<void**>(&rdpDisp_));
  oleObj_->QueryInterface(IID_IOleInPlaceObject, reinterpret_cast<void**>(&inPlaceObj_));
  if (!rdpDisp_) {
    errOut = "获取 RDP IDispatch 接口失败";
    disconnectAndDestroy();
    return false;
  }

  IConnectionPointContainer* cpc = nullptr;
  if (SUCCEEDED(oleObj_->QueryInterface(IID_IConnectionPointContainer, reinterpret_cast<void**>(&cpc))) && cpc) {
    if (SUCCEEDED(cpc->FindConnectionPoint(kDiidIMsTscAxEvents, &connPoint_)) && connPoint_) {
      sink_ = new EventSink(this);
      connPoint_->Advise(static_cast<IDispatch*>(sink_), &eventCookie_);
    }
    cpc->Release();
  }

  RECT axRc{0, 0, initBounds.w, initBounds.h};
  fitRect_ = RECT{initFit.x, initFit.y, initFit.x + initFit.w, initFit.y + initFit.h};
  viewportRect_ = axRc;
  site_->setViewportRect(axRc);

  oleObj_->DoVerb(OLEIVERB_INPLACEACTIVATE, nullptr, static_cast<IOleClientSite*>(site_), 0, wrapHwnd_, &axRc);
  oleObj_->DoVerb(OLEIVERB_SHOW, nullptr, static_cast<IOleClientSite*>(site_), 0, wrapHwnd_, &axRc);
  if (inPlaceObj_) {
    inPlaceObj_->SetObjectRects(&axRc, &axRc);
  }

  if (!configureControlBeforeConnect(cfg_, errOut)) {
    disconnectAndDestroy();
    return false;
  }
  syncViewportToParent();

  hr = dispCall0(rdpDisp_, 30);  // Connect()
  if (FAILED(hr)) {
    char buf[96];
    std::snprintf(buf, sizeof(buf), "发起 RDP 连接失败 (HRESULT 0x%08lX)", static_cast<unsigned long>(hr));
    errOut = buf;
    disconnectAndDestroy();
    return false;
  }
  return true;
}

IDispatch* RdpAxHost::queryAdvancedSettings() const {
  if (!rdpDisp_) return nullptr;
  IDispatch* adv = nullptr;
  // Query highest available AdvancedSettings interface (8 -> 7 -> 2)
  if (FAILED(dispGetDispatch(rdpDisp_, 600, &adv)) || !adv) {
    if (FAILED(dispGetDispatch(rdpDisp_, 507, &adv)) || !adv) {
      dispGetDispatch(rdpDisp_, 101, &adv);
    }
  }
  return adv;
}

bool RdpAxHost::configureControlBeforeConnect(const ViewerConfig& cfg, std::string& errOut) {
  if (cfg.host.empty()) {
    errOut = "目标主机地址为空";
    return false;
  }

  smartSizing_ = stream::shouldUseRdpSmartSizing(cfg.width, cfg.height, cfg.dynamicResolution);

  int w = cfg.width;
  int h = cfg.height;
  if (w <= 0 || h <= 0) {
    RECT rc{};
    GetClientRect(hostHwnd_, &rc);
    w = std::max<int>(640, rc.right - rc.left);
    h = std::max<int>(480, rc.bottom - rc.top);
  }
  const bool portrait = (h > w && w <= 2400);
  w = (std::clamp(w, portrait ? 480 : 640, portrait ? 2400 : 4096) & ~1);
  h = (std::clamp(h, portrait ? 640 : 480, portrait ? 4096 : 2400) & ~1);
  desktopWidth_ = w;
  desktopHeight_ = h;

  dispPutBstr(rdpDisp_, 1, utf8ToWide(cfg.host));  // Server
  if (!cfg.username.empty()) {
    dispPutBstr(rdpDisp_, 3, utf8ToWide(cfg.username));  // UserName
  }
  if (!cfg.domain.empty()) {
    dispPutBstr(rdpDisp_, 2, utf8ToWide(cfg.domain));  // Domain
  }
  dispPutBstr(rdpDisp_, 5, L"");  // ConnectingText
  dispPutI4(rdpDisp_, 12, desktopWidth_);                   // DesktopWidth
  dispPutI4(rdpDisp_, 13, desktopHeight_);                  // DesktopHeight
  dispPutI4(rdpDisp_, 100, 32);                             // ColorDepth
  dispPutBool(rdpDisp_, 104, false);                        // FullScreen (container-managed)

  if (IDispatch* adv = queryAdvancedSettings()) {
    // AudioCaptureRedirectionMode (IMsRdpClientAdvancedSettings7+).
    if (FAILED(dispPutBool(adv, 228, cfg.redirectMicrophone)) && cfg.redirectMicrophone) {
      adv->Release();
      errOut = "系统 RDP 控件无法启用麦克风，请在更多设置中关闭麦克风重定向后重试";
      return false;
    }
    dispPutI4(adv, 108, (cfg.port > 0 && cfg.port <= 65535) ? cfg.port : 3389);  // RDPPort
    if (!cfg.password.empty()) {
      dispPutBstr(adv, 186, utf8ToWide(cfg.password));  // ClearTextPassword
    }
    dispPutBool(adv, 173, true);                        // ContainerHandledFullScreen
    dispPutBool(adv, 187, false);                       // DisplayConnectionBar = FALSE (no ugly blue bar)
    dispPutBool(adv, 184, smartSizing_);                // SmartSizing (scale fixed resolutions seamlessly)
    dispPutI4(adv, 212, 2);                             // AuthenticationLevel = 2 (no cert warn)
    dispPutBool(adv, 17, true);                         // EnableCredSspSupport = TRUE
    dispPutBool(adv, 232, true);                        // NegotiateSecurityLayer = TRUE
    dispPutBool(adv, 206, true);                        // EnableAutoReconnect = TRUE
    dispPutI4(adv, 207, 20);                            // MaxReconnectAttempts = 20
    dispPutBool(adv, 102, true);                         // AcceleratorPassthrough = TRUE
    dispPutBool(adv, 111, true);                        // EnableWindowsKey = TRUE
    dispPutBool(adv, 189, false);                       // GrabFocusOnConnect = FALSE (host manages focus/upscale)
    dispPutBool(adv, 213, cfg.redirectClipboard);       // RedirectClipboard
    dispPutI4(adv, 215, cfg.redirectAudio ? 0 : 2);     // AudioRedirectionMode (0=local, 2=off)
    dispPutI4(adv, 121, 1);                             // Compress
    dispPutBool(adv, 236, true);                        // BandwidthDetection = TRUE
    dispPutI4(adv, 235, 6);                             // NetworkConnectionType = LAN (best quality)
    adv->Release();
  } else if (cfg.redirectMicrophone) {
    errOut = "无法获取 RDP 高级设置，未启用麦克风重定向";
    return false;
  }

  // Configure MsTscAx KeyboardHookMode before Connect() so IHWindowClass enables
  // VK_LWIN/VK_RWIN and WM_SYSKEYDOWN (Alt+Tab, Alt+Esc, etc.) inside the RDP pipeline
  // when ShortcutInterceptor forwards swallowed key events directly to IHWindowClass.
  IDispatch* secured = nullptr;
  if (FAILED(dispGetDispatch(rdpDisp_, 102, &secured)) || !secured) {
    dispGetDispatch(rdpDisp_, 97, &secured);
  }
  if (secured) {
    int hookMode = cfg.interceptSystemKeys ? 1 : 0;
    appliedHookMode_ = hookMode;
    HRESULT hkHr = dispPutI4(secured, 4, hookMode);
    long readBack = dispGetI2OrI4(secured, 4, -1);
    logViewer("[rdp] SecuredSettings.KeyboardHookMode put(%d) hr=0x%08lX val=%ld", hookMode, static_cast<unsigned long>(hkHr), readBack);
    secured->Release();
  } else {
    logViewer("[rdp] SecuredSettings query failed");
  }

  const bool hasFullCreds = !cfg.username.empty() && !cfg.password.empty();

  // Disable publisher/credential/clipboard/drive prompts using NonScriptable interfaces
  void* ns3 = nullptr;
  if (SUCCEEDED(oleObj_->QueryInterface(kIidIMsRdpClientNonScriptable3, &ns3)) && ns3) {
    vtableCall<HRESULT>(ns3, 136, VARIANT_FALSE);  // put_ShowRedirectionWarningDialog
    vtableCall<HRESULT>(ns3, 152, hasFullCreds ? VARIANT_FALSE : VARIANT_TRUE);  // put_PromptForCredentials
    vtableCall<HRESULT>(ns3, 168, VARIANT_TRUE);   // put_NegotiateSecurityLayer
    vtableCall<HRESULT>(ns3, 184, VARIANT_TRUE);   // put_EnableCredSspSupport
    vtableCall<HRESULT>(ns3, 248, VARIANT_FALSE);  // put_WarnAboutSendingCredentials
    vtableCall<HRESULT>(ns3, 264, VARIANT_FALSE);  // put_WarnAboutClipboardRedirection
    reinterpret_cast<IUnknown*>(ns3)->Release();
  }

  void* ns4 = nullptr;
  if (SUCCEEDED(oleObj_->QueryInterface(kIidIMsRdpClientNonScriptable4, &ns4)) && ns4) {
    vtableCall<HRESULT>(ns4, 312, VARIANT_TRUE);   // put_MarkRdpSettingsSecure
    vtableCall<HRESULT>(ns4, 344, VARIANT_FALSE);  // put_WarnAboutPrinterRedirection
    vtableCall<HRESULT>(ns4, 376, VARIANT_FALSE);  // put_PromptForCredsOnClient
    vtableCall<HRESULT>(ns4, 408, VARIANT_TRUE);   // put_TrustedZoneSite
    reinterpret_cast<IUnknown*>(ns4)->Release();
  }

  void* ns5 = nullptr;
  if (SUCCEEDED(oleObj_->QueryInterface(kIidIMsRdpClientNonScriptable5, &ns5)) && ns5) {
    vtableCall<HRESULT>(ns5, 464, VARIANT_TRUE);   // put_DisableConnectionBar
    vtableCall<HRESULT>(ns5, 488, VARIANT_FALSE);  // put_WarnAboutDirectXRedirection
    vtableCall<HRESULT>(ns5, 504, VARIANT_TRUE);   // put_AllowPromptingForCredentials (fallback if wrong pass)
    reinterpret_cast<IUnknown*>(ns5)->Release();
  }

  // Initial DPI scaling (IMsRdpExtendedSettings)
  uint32_t effScale = (cfg.scalePercent >= 100) ? static_cast<uint32_t>(std::clamp(cfg.scalePercent, 100, 500)) : 100u;
  extPutUint(oleObj_, L"DesktopScaleFactor", effScale);
  extPutUint(oleObj_, L"DeviceScaleFactor", 100u);
  return true;
}

LRESULT CALLBACK RdpAxHost::wrapWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  if (msg == WM_NCCREATE) {
    auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
    if (cs && cs->lpCreateParams) {
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(cs->lpCreateParams));
    }
    return DefWindowProcW(hwnd, msg, wp, lp);
  }
  auto* self = reinterpret_cast<RdpAxHost*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  if (self) {
    if (msg == WM_MOUSEACTIVATE) {
      self->syncThreadModifierKeyState("wrap_mouseactivate");
    }
    if (self->upscaling_) {
      if (msg == WM_MOUSEACTIVATE) {
        return MA_NOACTIVATE;
      }
      if (msg == WM_ACTIVATE && LOWORD(wp) != WA_INACTIVE &&
          self->hostHwnd_ && IsWindow(self->hostHwnd_)) {
        SetWindowPos(hwnd, self->hostHwnd_, 0, 0, 0, 0,
                     SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
      }
    }
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

bool RdpAxHost::ensureWrapWindow(int initW, int initH) {
  if (!hostHwnd_ || !IsWindow(hostHwnd_)) return false;
  if (wrapHwnd_ && IsWindow(wrapHwnd_)) return true;

  HINSTANCE hInst = reinterpret_cast<HINSTANCE>(GetWindowLongPtrW(hostHwnd_, GWLP_HINSTANCE));
  if (!hInst) hInst = GetModuleHandleW(nullptr);

  static bool classRegistered = false;
  if (!classRegistered) {
    WNDCLASSEXW wc{};
    wc.cbSize = sizeof(wc);
    wc.style = CS_DBLCLKS;
    wc.lpfnWndProc = &RdpAxHost::wrapWndProc;
    wc.hInstance = hInst;
    wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
    wc.hbrBackground = CreateSolidBrush(RGB(10, 10, 12));
    wc.lpszClassName = kWrapWndClassName;
    if (RegisterClassExW(&wc) != 0 || GetLastError() == ERROR_CLASS_ALREADY_EXISTS) {
      classRegistered = true;
    }
  }

  const int w = std::max<int>(1, initW);
  const int h = std::max<int>(1, initH);
  wrapHwnd_ = CreateWindowExW(
      0,
      kWrapWndClassName,
      L"",
      WS_CHILD | WS_VISIBLE | WS_CLIPCHILDREN | WS_CLIPSIBLINGS,
      0,
      0,
      w,
      h,
      hostHwnd_,
      nullptr,
      hInst,
      this);
  if (!wrapHwnd_) {
    logViewer("[rdp] ensureWrapWindow CreateWindowExW failed err=%lu",
              static_cast<unsigned long>(GetLastError()));
    return false;
  }
  SetWindowLongPtrW(wrapHwnd_, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(this));
  return true;
}

void RdpAxHost::destroyWrapWindow() {
  clearUpscaleThumbnail();
  upscaling_ = false;
  mouseCaptured_ = false;
  if (wrapHwnd_) {
    if (IsWindow(wrapHwnd_)) {
      SetWindowLongPtrW(wrapHwnd_, GWLP_USERDATA, 0);
      DestroyWindow(wrapHwnd_);
    }
    wrapHwnd_ = nullptr;
  }
}

void RdpAxHost::clearUpscaleThumbnail() {
  if (thumb_) {
    const auto& api = getDwmThumbApi();
    if (api.loaded && api.unregisterThumb) {
      api.unregisterThumb(reinterpret_cast<HTHUMBNAIL>(thumb_));
    }
    thumb_ = nullptr;
  }
}

bool RdpAxHost::updateUpscaleThumbnail(const RECT& destRc, bool visible) {
  if (!hostHwnd_ || !IsWindow(hostHwnd_) || !wrapHwnd_ || !IsWindow(wrapHwnd_)) return false;
  const auto& api = getDwmThumbApi();
  if (!api.loaded) {
    logViewer("[rdp] dwmapi thumbnail APIs unavailable");
    return false;
  }
  if (!thumb_) {
    HTHUMBNAIL hThumb = nullptr;
    HRESULT hrReg = api.registerThumb(hostHwnd_, wrapHwnd_, &hThumb);
    if (FAILED(hrReg) || !hThumb) {
      logViewer("[rdp] DwmRegisterThumbnail failed hr=0x%08lX", static_cast<unsigned long>(hrReg));
      return false;
    }
    thumb_ = static_cast<HANDLE>(hThumb);
  }
  DWM_THUMBNAIL_PROPERTIES props{};
  props.dwFlags = DWM_TNP_RECTDESTINATION | DWM_TNP_VISIBLE | DWM_TNP_OPACITY | DWM_TNP_SOURCECLIENTAREAONLY;
  props.rcDestination = destRc;
  props.opacity = 255;
  props.fVisible = visible ? TRUE : FALSE;
  props.fSourceClientAreaOnly = TRUE;
  HRESULT hrUpd = api.updateThumb(reinterpret_cast<HTHUMBNAIL>(thumb_), &props);
  if (FAILED(hrUpd)) {
    logViewer("[rdp] DwmUpdateThumbnailProperties failed hr=0x%08lX", static_cast<unsigned long>(hrUpd));
    clearUpscaleThumbnail();
    return false;
  }
  return true;
}

void RdpAxHost::applyRemoteCursor() const {
  if (HWND ih = findInputHandlerWindow()) {
    SendMessageW(ih, WM_SETCURSOR, reinterpret_cast<WPARAM>(ih), MAKELPARAM(HTCLIENT, WM_MOUSEMOVE));
  }
}

void RdpAxHost::setActiveXObjectRects(int x, int y, int width, int height) {
  if (width <= 0 || height <= 0) return;
  RECT rc{x, y, x + width, y + height};
  viewportRect_ = rc;
  if (site_) {
    site_->setViewportRect(rc);
  }
  if (inPlaceObj_) {
    inPlaceObj_->SetObjectRects(&rc, &rc);
  }
}

void RdpAxHost::resizeToRect(int x, int y, int width, int height) {
  if (width <= 0 || height <= 0) return;
  RECT fitRc{x, y, x + width, y + height};
  const bool fitChanged = !rectsEqual(fitRect_, fitRc);
  fitRect_ = fitRc;
  if (upscaling_) {
    setActiveXObjectRects(0, 0, desktopWidth_, desktopHeight_);
    syncUpscalePlacement();
    const bool hostVisible = hostHwnd_ && IsWindowVisible(hostHwnd_) && !IsIconic(hostHwnd_);
    updateUpscaleThumbnail(fitRc, hostVisible);
  } else {
    if (wrapHwnd_ && IsWindow(wrapHwnd_)) {
      MoveWindow(wrapHwnd_, x, y, width, height, TRUE);
      setActiveXObjectRects(0, 0, width, height);
    } else {
      setActiveXObjectRects(x, y, width, height);
    }
  }
  if (fitChanged && hostHwnd_ && IsWindow(hostHwnd_)) {
    InvalidateRect(hostHwnd_, nullptr, TRUE);
  }
}

void RdpAxHost::syncUpscalePlacement() {
  if (!upscaling_ || !hostHwnd_ || !IsWindow(hostHwnd_) || !wrapHwnd_ || !IsWindow(wrapHwnd_)) return;
  const int srcW = std::max<int>(1, desktopWidth_);
  const int srcH = std::max<int>(1, desktopHeight_);
  const int fitW = std::max<int>(srcW, static_cast<int>(fitRect_.right - fitRect_.left));
  const int fitH = std::max<int>(srcH, static_cast<int>(fitRect_.bottom - fitRect_.top));
  POINT pt{
      fitRect_.left + std::max<int>(0, (fitW - srcW) / 2),
      fitRect_.top + std::max<int>(0, (fitH - srcH) / 2),
  };
  if (!ClientToScreen(hostHwnd_, &pt)) return;

  const bool hostVisible = IsWindowVisible(hostHwnd_) && !IsIconic(hostHwnd_);
  RECT curWr{};
  GetWindowRect(wrapHwnd_, &curWr);
  const bool samePos =
      (curWr.left == pt.x && curWr.top == pt.y &&
       (curWr.right - curWr.left) == srcW &&
       (curWr.bottom - curWr.top) == srcH);
  const bool zOk = (GetWindow(hostHwnd_, GW_HWNDNEXT) == wrapHwnd_);
  const bool visOk = ((IsWindowVisible(wrapHwnd_) != FALSE) == hostVisible);
  if (samePos && zOk && visOk) return;

  UINT flags = SWP_NOACTIVATE | (hostVisible ? SWP_SHOWWINDOW : SWP_HIDEWINDOW);
  SetWindowPos(wrapHwnd_, hostHwnd_, pt.x, pt.y, srcW, srcH, flags);
}

void RdpAxHost::syncUpscaleVisibility(bool visible) {
  if (!upscaling_ || !wrapHwnd_ || !IsWindow(wrapHwnd_)) return;
  const bool show = visible && hostHwnd_ && IsWindow(hostHwnd_) && !IsIconic(hostHwnd_);
  if (show) {
    syncUpscalePlacement();
    updateUpscaleThumbnail(fitRect_, true);
  } else {
    if (mouseCaptured_ && GetCapture() == hostHwnd_) {
      ReleaseCapture();
    }
    mouseCaptured_ = false;
    updateUpscaleThumbnail(fitRect_, false);
    ShowWindow(wrapHwnd_, SW_HIDE);
  }
}

void RdpAxHost::notifyUpscaleFocusLost() {
  if (!upscaling_) return;
  if (mouseCaptured_ && hostHwnd_ && GetCapture() == hostHwnd_) {
    ReleaseCapture();
  }
  mouseCaptured_ = false;
  if (HWND ih = findInputHandlerWindow()) {
    SendMessageW(ih, WM_KILLFOCUS, 0, 0);
  }
}

bool RdpAxHost::handleUpscaleWindowMessage(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp, LRESULT& lres, bool panelOpen) {
  if (!upscaling_ || hwnd != hostHwnd_) return false;

  if (msg == WM_CAPTURECHANGED) {
    if (reinterpret_cast<HWND>(lp) != hwnd) {
      mouseCaptured_ = false;
    }
    return false;
  }

  if (panelOpen || viewOnly_) {
    if (mouseCaptured_ && GetCapture() == hwnd) {
      ReleaseCapture();
    }
    mouseCaptured_ = false;
    return false;
  }

  HWND ih = findInputHandlerWindow();
  if (!ih || !IsWindow(ih)) return false;

  const stream::AspectFitRect fit{
      fitRect_.left,
      fitRect_.top,
      std::max<int>(1, fitRect_.right - fitRect_.left),
      std::max<int>(1, fitRect_.bottom - fitRect_.top),
  };
  const uint32_t remoteW = static_cast<uint32_t>(std::max<int>(1, desktopWidth_));
  const uint32_t remoteH = static_cast<uint32_t>(std::max<int>(1, desktopHeight_));

  switch (msg) {
    case WM_SETCURSOR:
      if (LOWORD(lp) == HTCLIENT) {
        if (mouseCaptured_) {
          applyRemoteCursor();
          lres = TRUE;
          return true;
        }
        POINT curPt{};
        if (GetCursorPos(&curPt) && ScreenToClient(hwnd, &curPt) && PtInRect(&fitRect_, curPt)) {
          applyRemoteCursor();
          lres = TRUE;
          return true;
        }
      }
      return false;

    case WM_MOUSEMOVE: {
      const int cx = GET_X_LPARAM(lp);
      const int cy = GET_Y_LPARAM(lp);
      uint16_t rx = 0, ry = 0;
      stream::mapClientToStreamCoords(cx, cy, fit, remoteW, remoteH, rx, ry);
      PostMessageW(ih, WM_MOUSEMOVE, wp, MAKELPARAM(rx, ry));
      if (mouseCaptured_ || PtInRect(&fitRect_, POINT{cx, cy})) {
        applyRemoteCursor();
      }
      lres = 0;
      return true;
    }

    case WM_LBUTTONDOWN:
    case WM_RBUTTONDOWN:
    case WM_MBUTTONDOWN:
    case WM_XBUTTONDOWN:
    case WM_LBUTTONDBLCLK:
    case WM_RBUTTONDBLCLK:
    case WM_MBUTTONDBLCLK:
    case WM_XBUTTONDBLCLK: {
      if (GetFocus() != hwnd) {
        ::SetFocus(hwnd);
      } else {
        syncThreadModifierKeyState("upscale_click_setfocus");
        SendMessageW(ih, WM_SETFOCUS, reinterpret_cast<WPARAM>(hwnd), 0);
      }
      if (GetCapture() != hwnd) {
        SetCapture(hwnd);
        mouseCaptured_ = true;
      }
      const int cx = GET_X_LPARAM(lp);
      const int cy = GET_Y_LPARAM(lp);
      uint16_t rx = 0, ry = 0;
      stream::mapClientToStreamCoords(cx, cy, fit, remoteW, remoteH, rx, ry);
      PostMessageW(ih, msg, wp, MAKELPARAM(rx, ry));
      applyRemoteCursor();
      lres = (msg == WM_XBUTTONDOWN || msg == WM_XBUTTONDBLCLK) ? TRUE : 0;
      return true;
    }

    case WM_LBUTTONUP:
    case WM_RBUTTONUP:
    case WM_MBUTTONUP:
    case WM_XBUTTONUP: {
      const int cx = GET_X_LPARAM(lp);
      const int cy = GET_Y_LPARAM(lp);
      uint16_t rx = 0, ry = 0;
      stream::mapClientToStreamCoords(cx, cy, fit, remoteW, remoteH, rx, ry);
      PostMessageW(ih, msg, wp, MAKELPARAM(rx, ry));
      constexpr WPARAM kMouseButtonsMask =
          MK_LBUTTON | MK_RBUTTON | MK_MBUTTON | MK_XBUTTON1 | MK_XBUTTON2;
      if ((wp & kMouseButtonsMask) == 0 && GetCapture() == hwnd) {
        ReleaseCapture();
        mouseCaptured_ = false;
      }
      lres = (msg == WM_XBUTTONUP) ? TRUE : 0;
      return true;
    }

    case WM_MOUSEWHEEL:
    case WM_MOUSEHWHEEL: {
      POINT clientPt{GET_X_LPARAM(lp), GET_Y_LPARAM(lp)};
      ScreenToClient(hwnd, &clientPt);
      uint16_t rx = 0, ry = 0;
      stream::mapClientToStreamCoords(clientPt.x, clientPt.y, fit, remoteW, remoteH, rx, ry);
      POINT rdpScreenPt{static_cast<LONG>(rx), static_cast<LONG>(ry)};
      ClientToScreen(ih, &rdpScreenPt);
      PostMessageW(ih, msg, wp,
                   MAKELPARAM(static_cast<short>(rdpScreenPt.x),
                              static_cast<short>(rdpScreenPt.y)));
      lres = 0;
      return true;
    }

    case WM_KEYDOWN:
    case WM_KEYUP:
    case WM_SYSKEYDOWN:
    case WM_SYSKEYUP:
    case WM_CHAR:
    case WM_DEADCHAR:
    case WM_SYSCHAR:
    case WM_IME_CHAR:
      PostMessageW(ih, msg, wp, lp);
      lres = 0;
      return true;

    default:
      return false;
  }
}

void RdpAxHost::syncViewportToParent() {
  if (!hostHwnd_ || !IsWindow(hostHwnd_)) return;
  RECT rc{};
  if (!GetClientRect(hostHwnd_, &rc)) return;
  const int clientW = rc.right - rc.left;
  const int clientH = rc.bottom - rc.top;
  if (clientW <= 0 || clientH <= 0) return;

  const int aspectW = (desktopWidth_ > 0) ? desktopWidth_ : cfg_.width;
  const int aspectH = (desktopHeight_ > 0) ? desktopHeight_ : cfg_.height;
  const stream::AspectFitRect fit = stream::computeRdpViewportRect(
      clientW, clientH, aspectW, aspectH, smartSizing_);
  const bool wantUpscale =
      wrapHwnd_ && IsWindow(wrapHwnd_) &&
      stream::shouldUpscaleRdpViewport(fit, aspectW, aspectH, smartSizing_);
  const RECT fitRc{fit.x, fit.y, fit.x + fit.w, fit.y + fit.h};
  const bool fitChanged = !rectsEqual(fitRect_, fitRc);
  fitRect_ = fitRc;

  if (wantUpscale) {
    const int srcW = std::max<int>(1, aspectW);
    const int srcH = std::max<int>(1, aspectH);
    const bool enteringUpscale = !upscaling_;
    if (enteringUpscale) {
      SetParent(wrapHwnd_, nullptr);
      LONG_PTR style = GetWindowLongPtrW(wrapHwnd_, GWL_STYLE);
      style = (style & ~WS_CHILD) | WS_POPUP | WS_CLIPCHILDREN | WS_VISIBLE;
      SetWindowLongPtrW(wrapHwnd_, GWL_STYLE, style);
      LONG_PTR exStyle = GetWindowLongPtrW(wrapHwnd_, GWL_EXSTYLE);
      exStyle |= (WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE);
      SetWindowLongPtrW(wrapHwnd_, GWL_EXSTYLE, exStyle);
      upscaling_ = true;
    }
    setActiveXObjectRects(0, 0, srcW, srcH);
    syncUpscalePlacement();
    const bool hostVisible = IsWindowVisible(hostHwnd_) && !IsIconic(hostHwnd_);
    if (!updateUpscaleThumbnail(fitRc, hostVisible)) {
      clearUpscaleThumbnail();
      upscaling_ = false;
    } else {
      if (enteringUpscale) {
        logViewer("[rdp] upscale enabled src=%dx%d dst=%dx%d", srcW, srcH, fit.w, fit.h);
        HWND curFocus = GetFocus();
        if (GetForegroundWindow() == hostHwnd_ &&
            (curFocus == wrapHwnd_ || (curFocus && IsChild(wrapHwnd_, curFocus)))) {
          ::SetFocus(hostHwnd_);
          if (HWND ih = findInputHandlerWindow()) {
            syncThreadModifierKeyState("upscale_enter_setfocus");
            SendMessageW(ih, WM_SETFOCUS, reinterpret_cast<WPARAM>(hostHwnd_), 0);
          }
        }
      }
      if ((fitChanged || enteringUpscale) && IsWindow(hostHwnd_)) {
        InvalidateRect(hostHwnd_, nullptr, TRUE);
      }
      return;
    }
  }

  const bool leavingUpscale =
      upscaling_ || thumb_ != nullptr ||
      (wrapHwnd_ && GetParent(wrapHwnd_) != hostHwnd_);
  if (leavingUpscale) {
    if (mouseCaptured_ && GetCapture() == hostHwnd_) {
      ReleaseCapture();
    }
    mouseCaptured_ = false;
    clearUpscaleThumbnail();
    upscaling_ = false;
    if (wrapHwnd_ && IsWindow(wrapHwnd_)) {
      LONG_PTR exStyle = GetWindowLongPtrW(wrapHwnd_, GWL_EXSTYLE);
      exStyle &= ~(WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE);
      SetWindowLongPtrW(wrapHwnd_, GWL_EXSTYLE, exStyle);
      SetParent(wrapHwnd_, hostHwnd_);
      LONG_PTR style = GetWindowLongPtrW(wrapHwnd_, GWL_STYLE);
      style = (style & ~WS_POPUP) | WS_CHILD | WS_CLIPCHILDREN | WS_CLIPSIBLINGS | WS_VISIBLE;
      SetWindowLongPtrW(wrapHwnd_, GWL_STYLE, style);
    }
    logViewer("[rdp] upscale disabled -> child mode %dx%d", fit.w, fit.h);
  }

  const stream::AspectFitRect axBounds = stream::computeRdpActiveXBounds(
      fit, aspectW, aspectH, smartSizing_);
  if (wrapHwnd_ && IsWindow(wrapHwnd_)) {
    const UINT swpFlags = SWP_NOZORDER | SWP_NOACTIVATE | SWP_SHOWWINDOW |
                          (leavingUpscale ? SWP_FRAMECHANGED : 0);
    SetWindowPos(wrapHwnd_, nullptr, axBounds.x, axBounds.y, axBounds.w, axBounds.h, swpFlags);
    setActiveXObjectRects(0, 0, axBounds.w, axBounds.h);
    EnableWindow(wrapHwnd_, viewOnly_ ? FALSE : TRUE);
    if (!viewOnly_ && leavingUpscale && GetForegroundWindow() == hostHwnd_ && GetFocus() == hostHwnd_) {
      focusControl();
    }
  } else {
    setActiveXObjectRects(axBounds.x, axBounds.y, axBounds.w, axBounds.h);
  }
  if (fitChanged || leavingUpscale) {
    InvalidateRect(hostHwnd_, nullptr, TRUE);
  }
}

void RdpAxHost::setViewOnly(bool viewOnly) {
  if (viewOnly_ == viewOnly) return;
  viewOnly_ = viewOnly;
  if (viewOnly_) {
    if (mouseCaptured_ && hostHwnd_ && GetCapture() == hostHwnd_) {
      ReleaseCapture();
    }
    mouseCaptured_ = false;
    notifyUpscaleFocusLost();
    if (!upscaling_ && wrapHwnd_ && IsWindow(wrapHwnd_)) {
      EnableWindow(wrapHwnd_, FALSE);
    }
    focusHostWindow();
    if (hostHwnd_ && IsWindow(hostHwnd_)) {
      ::SetCursor(::LoadCursorW(nullptr, IDC_ARROW));
    }
  } else {
    if (!upscaling_ && wrapHwnd_ && IsWindow(wrapHwnd_)) {
      EnableWindow(wrapHwnd_, TRUE);
    }
  }
}

bool RdpAxHost::setSmartSizing(bool enabled) {
  smartSizing_ = enabled;
  if (!rdpDisp_) return false;
  IDispatch* adv = queryAdvancedSettings();
  if (!adv) return false;
  HRESULT hr = dispPutBool(adv, 184, enabled);
  logViewer("[rdp] setSmartSizing(%d) hr=0x%08lX", enabled ? 1 : 0, static_cast<unsigned long>(hr));
  adv->Release();
  syncViewportToParent();
  return SUCCEEDED(hr);
}

void RdpAxHost::setDisplayPreferences(int width, int height, int scalePercent, bool dynamicResolution) {
  cfg_.width = width;
  cfg_.height = height;
  cfg_.scalePercent = scalePercent;
  cfg_.dynamicResolution = dynamicResolution;
  if (width > 0 && height > 0 && !isConnected()) {
    desktopWidth_ = (std::clamp(width, 640, 4096) & ~1);
    desktopHeight_ = (std::clamp(height, 480, 2400) & ~1);
  }
}

HWND RdpAxHost::findInputHandlerWindow() const {
  if (!wrapHwnd_ || !IsWindow(wrapHwnd_)) return nullptr;
  HWND found = nullptr;
  EnumChildWindows(
      wrapHwnd_,
      [](HWND hwnd, LPARAM lp) -> BOOL {
        wchar_t cls[64]{};
        if (GetClassNameW(hwnd, cls, 64) > 0 && wcscmp(cls, L"IHWindowClass") == 0) {
          *reinterpret_cast<HWND*>(lp) = hwnd;
          return FALSE;
        }
        return TRUE;
      },
      reinterpret_cast<LPARAM>(&found));
  return found;
}

void RdpAxHost::syncThreadModifierKeyState(const char* reason) {
  BYTE kb[256]{};
  if (!GetKeyboardState(kb)) return;
  static constexpr UINT kModVks[8] = {
      VK_LSHIFT, VK_RSHIFT, VK_LCONTROL, VK_RCONTROL, VK_LMENU, VK_RMENU, VK_LWIN, VK_RWIN,
  };
  static constexpr const char* kModNames[8] = {
      "LShift", "RShift", "LCtrl", "RCtrl", "LAlt", "RAlt", "LWin", "RWin",
  };
  bool asyncDown[8]{};
  for (int i = 0; i < 8; ++i) {
    asyncDown[i] = (GetAsyncKeyState(static_cast<int>(kModVks[i])) & 0x8000) != 0;
  }
  bool changed = false;
  const uint32_t clearedMask = ShortcutInterceptor::syncModifierKeyStateBytes(kb, asyncDown, &changed);
  if (!changed) return;
  const BOOL ok = SetKeyboardState(kb);
  if (clearedMask != 0) {
    std::string names;
    for (int i = 0; i < 8; ++i) {
      if ((clearedMask & (1u << i)) != 0) {
        if (!names.empty()) names += ",";
        names += kModNames[i];
      }
    }
    logViewer("[rdp] cleared latched thread modifier state (%s) ok=%d keys=%s",
              reason ? reason : "unknown", ok ? 1 : 0, names.c_str());
  }
}

void RdpAxHost::focusControl() {
  if (viewOnly_) {
    focusHostWindow();
    return;
  }
  if (!oleObj_ || !hostHwnd_ || !IsWindow(hostHwnd_)) return;
  if (GetForegroundWindow() != hostHwnd_) return;
  // Clear latched 0x80 modifier bits written by mstscax.dll's SetKeyboardState() on WM_KEYDOWN
  // before WM_SETFOCUS triggers mstscax.dll's modifier re-sync (0x18011D158 / GetKeyState).
  syncThreadModifierKeyState("focus_control");
  if (upscaling_) {
    if (GetFocus() != hostHwnd_) {
      ::SetFocus(hostHwnd_);
    }
    if (HWND ih = findInputHandlerWindow()) {
      SendMessageW(ih, WM_SETFOCUS, reinterpret_cast<WPARAM>(hostHwnd_), 0);
    }
    return;
  }
  HWND container = (wrapHwnd_ && IsWindow(wrapHwnd_)) ? wrapHwnd_ : hostHwnd_;
  RECT rc = viewportRect_;
  if (rc.right <= rc.left || rc.bottom <= rc.top) {
    GetClientRect(container, &rc);
  }
  oleObj_->DoVerb(OLEIVERB_UIACTIVATE, nullptr, static_cast<IOleClientSite*>(site_), 0, container, &rc);
  HWND child = findInputHandlerWindow();
  if (!child) {
    child = GetWindow(container, GW_CHILD);
  }
  if (child) {
    ::SetFocus(child);
  }
}

void RdpAxHost::focusHostWindow() {
  if (upscaling_) {
    notifyUpscaleFocusLost();
  }
  if (hostHwnd_ && IsWindow(hostHwnd_) && GetForegroundWindow() == hostHwnd_ && GetFocus() != hostHwnd_) {
    ::SetFocus(hostHwnd_);
  }
}

void RdpAxHost::updateKeyboardHookMode(bool enabled) {
  if (!rdpDisp_) return;
  IDispatch* secured = nullptr;
  if (FAILED(dispGetDispatch(rdpDisp_, 102, &secured)) || !secured) {
    dispGetDispatch(rdpDisp_, 97, &secured);
  }
  if (secured) {
    int mode = enabled ? 1 : 0;
    HRESULT hr = dispPutI4(secured, 4, mode);
    logViewer("[rdp] updateKeyboardHookMode(%d) hr=0x%08lX", mode, static_cast<unsigned long>(hr));
    secured->Release();
  }
}

bool RdpAxHost::isConnected() const {
  return rdpDisp_ && dispGetI2OrI4(rdpDisp_, 6, 0) == 1;
}

bool RdpAxHost::updateDisplaySettings(uint32_t desktopW, uint32_t desktopH, uint32_t desktopScaleFactor, uint32_t deviceScaleFactor) {
  if (!rdpDisp_) return false;
  uint32_t safeW = static_cast<uint32_t>(std::clamp<int>(static_cast<int>(desktopW), 640, 4096) & ~1);
  uint32_t safeH = static_cast<uint32_t>(std::clamp<int>(static_cast<int>(desktopH), 480, 2400) & ~1);
  uint32_t safeScale = (desktopScaleFactor >= 100) ? std::clamp<uint32_t>(desktopScaleFactor, 100u, 500u) : 100u;
  uint32_t safeDevScale = (deviceScaleFactor == 140 || deviceScaleFactor == 180) ? deviceScaleFactor : 100u;

  // Approximate physical millimeters at 96 DPI so Windows server honors DisplayControl PDU.
  uint32_t physW = std::max<uint32_t>(100u, static_cast<uint32_t>(MulDiv(static_cast<int>(safeW), 254, 960)));
  uint32_t physH = std::max<uint32_t>(100u, static_cast<uint32_t>(MulDiv(static_cast<int>(safeH), 254, 960)));

  VARIANT args[7]{};
  // COM IDispatch::Invoke takes arguments in reverse order
  args[6].vt = VT_UI4; args[6].ulVal = safeW;
  args[5].vt = VT_UI4; args[5].ulVal = safeH;
  args[4].vt = VT_UI4; args[4].ulVal = physW;
  args[3].vt = VT_UI4; args[3].ulVal = physH;
  args[2].vt = VT_UI4; args[2].ulVal = 0u;  // orientation = landscape
  args[1].vt = VT_UI4; args[1].ulVal = safeScale;
  args[0].vt = VT_UI4; args[0].ulVal = safeDevScale;

  DISPPARAMS dp{};
  dp.rgvarg = args;
  dp.cArgs = 7;

  // DISPID 802 = UpdateSessionDisplaySettings on IMsRdpClient9 / IMsRdpClient10
  HRESULT hr = rdpDisp_->Invoke(802, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_METHOD, &dp, nullptr, nullptr, nullptr);
  if (SUCCEEDED(hr)) {
    desktopWidth_ = static_cast<int>(safeW);
    desktopHeight_ = static_cast<int>(safeH);
    return true;
  }
  return false;
}

bool RdpAxHost::reconnect(uint32_t width, uint32_t height) {
  if (!rdpDisp_) return false;
  uint32_t safeW = static_cast<uint32_t>(std::clamp<int>(static_cast<int>(width), 640, 4096) & ~1);
  uint32_t safeH = static_cast<uint32_t>(std::clamp<int>(static_cast<int>(height), 480, 2400) & ~1);
  VARIANT args[2]{};
  args[1].vt = VT_UI4; args[1].ulVal = safeW;
  args[0].vt = VT_UI4; args[0].ulVal = safeH;
  DISPPARAMS dp{};
  dp.rgvarg = args;
  dp.cArgs = 2;
  // DISPID 702 = Reconnect
  HRESULT hr = rdpDisp_->Invoke(702, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_METHOD, &dp, nullptr, nullptr, nullptr);
  if (SUCCEEDED(hr)) {
    desktopWidth_ = static_cast<int>(safeW);
    desktopHeight_ = static_cast<int>(safeH);
    return true;
  }
  return false;
}

bool RdpAxHost::reconnectTarget(const std::string& host, int port, uint32_t width, uint32_t height) {
  if (!rdpDisp_ || host.empty()) return false;
  const bool sameTarget = (host == cfg_.host && port == cfg_.port);
  cfg_.host = host;
  cfg_.port = port;
  if (cfg_.width > 0 && cfg_.height > 0 && width >= 640 && height >= 480) {
    cfg_.width = static_cast<int>(width);
    cfg_.height = static_cast<int>(height);
  }

  // DISPID 6 Connected property: 0 = NotConnected, 1 = Connected, 2 = Connecting / Reconnecting
  const long connState = dispGetI2OrI4(rdpDisp_, 6, 0);
  logViewer("[rdp] reconnectTarget host=%s port=%d same=%d connState=%ld autoRec=%d",
            host.c_str(), port, sameTarget ? 1 : 0, connState, autoReconnecting_ ? 1 : 0);

  if (sameTarget && (autoReconnecting_ || connState == 2)) {
    // MsTscAx is already auto-reconnecting toward this stable local forwarding port.
    return true;
  }

  if (connState == 0) {
    // Control is disconnected: re-apply settings/password/port cleanly and invoke Connect() (DISPID 30),
    // because IMsRdpClient::Reconnect (DISPID 702) fails when disconnected or changing endpoints.
    pendingConnect_ = false;
    autoReconnecting_ = false;
    std::string errOut;
    if (!configureControlBeforeConnect(cfg_, errOut)) {
      logViewer("[rdp] reconnectTarget configure failed: %s", errOut.c_str());
      return false;
    }
    syncViewportToParent();
    HRESULT hc = dispCall0(rdpDisp_, 30);
    logViewer("[rdp] reconnectTarget Connect() hr=0x%08lX", static_cast<unsigned long>(hc));
    if (SUCCEEDED(hc)) {
      if (callbacks_.onConnecting) callbacks_.onConnecting();
      return true;
    }
    return false;
  }

  if (sameTarget && connState == 1) {
    return true;
  }

  // Connected or auto-reconnecting to an old endpoint: request Disconnect() first so OnDisconnected
  // triggers a clean Connect() against the new host/port.
  pendingConnect_ = true;
  HRESULT hd = dispCall0(rdpDisp_, 31);  // Disconnect()
  logViewer("[rdp] reconnectTarget Disconnect() hr=0x%08lX", static_cast<unsigned long>(hd));
  if (FAILED(hd) && dispGetI2OrI4(rdpDisp_, 6, 0) == 0) {
    pendingConnect_ = false;
    std::string errOut;
    if (!configureControlBeforeConnect(cfg_, errOut)) return false;
    syncViewportToParent();
    return SUCCEEDED(dispCall0(rdpDisp_, 30));
  }
  return SUCCEEDED(hd);
}

bool RdpAxHost::sendKeySequence(const VARIANT_BOOL* keyUp, const LONG* scanCodes, LONG count) {
  if (!oleObj_ || !keyUp || !scanCodes || count <= 0) return false;
  void* ns = nullptr;
  if (FAILED(oleObj_->QueryInterface(kIidIMsRdpClientNonScriptable, &ns)) || !ns) return false;
  HRESULT hr = vtableCall<HRESULT>(
      ns,
      112,
      count,
      const_cast<VARIANT_BOOL*>(keyUp),
      const_cast<LONG*>(scanCodes));
  reinterpret_cast<IUnknown*>(ns)->Release();
  if (FAILED(hr)) {
    logViewer("[rdp] SendKeys count=%ld first=0x%lX hr=0x%08lX", count, static_cast<unsigned long>(scanCodes[0]), static_cast<unsigned long>(hr));
  }
  return SUCCEEDED(hr);
}

bool RdpAxHost::sendCtrlAltDel() {
  if (viewOnly_) return false;
  VARIANT_BOOL keyUp[6] = {VARIANT_FALSE, VARIANT_FALSE, VARIANT_FALSE, VARIANT_TRUE, VARIANT_TRUE, VARIANT_TRUE};
  LONG scanCodes[6] = {0x1D, 0x38, 0x153, 0x153, 0x38, 0x1D};  // LCtrl + LAlt + ExtDel
  return sendKeySequence(keyUp, scanCodes, 6);
}

bool RdpAxHost::sendWinKeyTap() {
  if (viewOnly_) return false;
  if (appliedHookMode_ == 1 && findInputHandlerWindow() != nullptr) {
    bool d = sendHookKey(VK_LWIN, 0x15B, false, false);
    bool u = sendHookKey(VK_LWIN, 0x15B, true, false);
    return d && u;
  }
  VARIANT_BOOL keyUp[2] = {VARIANT_FALSE, VARIANT_TRUE};
  LONG scanCodes[2] = {0x15B, 0x15B};  // LWin
  return sendKeySequence(keyUp, scanCodes, 2);
}

bool RdpAxHost::sendHookKey(UINT vkCode, LONG scanCodeWithExt, bool isKeyUp, bool altDown) {
  if (viewOnly_ || vkCode == 0) return false;
  HWND ih = findInputHandlerWindow();
  if (!ih || !IsWindow(ih)) {
    logViewer("[rdp] sendHookKey fallback to SendKeys (ih missing) vk=0x%X sc=0x%lX up=%d",
              vkCode, static_cast<unsigned long>(scanCodeWithExt), isKeyUp ? 1 : 0);
    return sendScanCode(scanCodeWithExt, isKeyUp);
  }
  const bool isExtended = (scanCodeWithExt & 0x100) != 0;
  const UINT scan8 = static_cast<UINT>(scanCodeWithExt & 0xFF);
  const UINT msg = altDown
      ? (isKeyUp ? WM_SYSKEYUP : WM_SYSKEYDOWN)
      : (isKeyUp ? WM_KEYUP : WM_KEYDOWN);
  // Match mstscax.dll's exact WH_KEYBOARD_LL -> IHWindowClass PostMessageW lParam layout:
  // repeat=1, scan8 in bits 16..23, extended bit 24, Alt context bit 29, transition bit 31.
  // Bit 30 stays 0 on single strokes because IHWindowClass maps bit 30 to KBDFLAGS_REPEAT.
  const LPARAM lParam =
      static_cast<LPARAM>(1) |
      (static_cast<LPARAM>(scan8) << 16) |
      (isExtended ? (static_cast<LPARAM>(1) << 24) : 0) |
      (altDown ? (static_cast<LPARAM>(1) << 29) : 0) |
      (isKeyUp ? (static_cast<LPARAM>(1) << 31) : 0);
  const BOOL ok = PostMessageW(ih, msg, static_cast<WPARAM>(vkCode), lParam);
  if (!ok) {
    logViewer("[rdp] PostMessageW(ih=%p) failed err=%lu vk=0x%X sc=0x%lX up=%d",
              (void*)ih, static_cast<unsigned long>(GetLastError()), vkCode,
              static_cast<unsigned long>(scanCodeWithExt), isKeyUp ? 1 : 0);
    return false;
  }
  return true;
}

bool RdpAxHost::sendScanCode(LONG scanCodeWithExt, bool isKeyUp) {
  if (scanCodeWithExt == 0) return false;
  VARIANT_BOOL ku = isKeyUp ? VARIANT_TRUE : VARIANT_FALSE;
  LONG sc = scanCodeWithExt;
  return sendKeySequence(&ku, &sc, 1);
}

void RdpAxHost::releaseScanCodes(const std::vector<LONG>& scanCodes) {
  if (scanCodes.empty()) return;
  std::vector<VARIANT_BOOL> keyUp(scanCodes.size(), VARIANT_TRUE);
  sendKeySequence(keyUp.data(), scanCodes.data(), static_cast<LONG>(scanCodes.size()));
}

void RdpAxHost::disconnectAndDestroy() {
  if (destroying_) return;
  destroying_ = true;

  if (mouseCaptured_ && hostHwnd_ && GetCapture() == hostHwnd_) {
    ReleaseCapture();
  }
  mouseCaptured_ = false;
  clearUpscaleThumbnail();

  if (connPoint_ && eventCookie_ != 0) {
    connPoint_->Unadvise(eventCookie_);
    eventCookie_ = 0;
  }
  if (connPoint_) {
    connPoint_->Release();
    connPoint_ = nullptr;
  }
  if (sink_) {
    sink_->detachOwner();
    sink_->Release();
    sink_ = nullptr;
  }
  if (rdpDisp_) {
    if (isConnected()) {
      dispCall0(rdpDisp_, 31);  // Disconnect()
    }
    rdpDisp_->Release();
    rdpDisp_ = nullptr;
  }
  if (inPlaceObj_) {
    inPlaceObj_->InPlaceDeactivate();
    inPlaceObj_->Release();
    inPlaceObj_ = nullptr;
  }
  if (oleObj_) {
    oleObj_->Close(OLECLOSE_NOSAVE);
    oleObj_->SetClientSite(nullptr);
    oleObj_->Release();
    oleObj_ = nullptr;
  }
  if (site_) {
    site_->Release();
    site_ = nullptr;
  }
  destroyWrapWindow();
  hostHwnd_ = nullptr;
}

std::string RdpAxHost::describeDisconnectReason(int reasonCode) {
  if (rdpDisp_) {
    BSTR errText = nullptr;
    VARIANT args[2]{};
    VARIANT ret{};
    VariantInit(&ret);
    args[1].vt = VT_I4; args[1].lVal = reasonCode;
    args[0].vt = VT_I4; args[0].lVal = 0;
    DISPPARAMS dp{};
    dp.rgvarg = args;
    dp.cArgs = 2;
    if (SUCCEEDED(rdpDisp_->Invoke(503, IID_NULL, LOCALE_USER_DEFAULT, DISPATCH_METHOD, &dp, &ret, nullptr, nullptr))) {
      if (ret.vt == VT_BSTR && ret.bstrVal) {
        std::string txt = wideToUtf8(ret.bstrVal);
        VariantClear(&ret);
        if (!txt.empty()) return txt;
      }
      VariantClear(&ret);
    }
    if (errText) SysFreeString(errText);
  }
  switch (reasonCode) {
    case 0: return "";
    case 1: return "本地主动断开";
    case 2: return "远程会话已由用户注销";
    case 3: return "远程会话被管理员或系统断开";
    case 260: return "DNS 解析失败";
    case 516: return "无法连接到远程端口";
    case 2055: return "登录失败，请检查用户名或密码";
    case 2308: return "网络连接已关闭";
    default: {
      char buf[48];
      std::snprintf(buf, sizeof(buf), "连接中断 (%d)", reasonCode);
      return buf;
    }
  }
}

}  // namespace ldq_viewer
