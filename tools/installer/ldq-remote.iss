; LDQ Remote Windows Installer Script (Inno Setup 6 Unicode)

#ifndef MyRepoRoot
  #define MyRepoRoot "..\.."
#endif
#ifndef MyAppVersion
  #define MyAppVersion "0.1.0"
#endif
#ifndef MyAppVersionTag
  #define MyAppVersionTag "v0.1.0"
#endif
#ifndef MyWinVer
  #define MyWinVer MyAppVersion + ".0"
#endif
#ifndef MyArch
  #define MyArch "amd64"
#endif
#ifndef MyStageDir
  #define MyStageDir MyRepoRoot + "\build\stage\windows-" + MyArch
#endif

[Setup]
AppId={{6F5A2E4C-9E3B-4B4A-9A91-2B7F8D6A4C10}
AppName=LDQ远程
AppVersion={#MyAppVersion}
AppVerName=LDQ远程 {#MyAppVersionTag}
AppPublisher=LDQ
DefaultDirName={code:GetDefaultInstallDir}
DirExistsWarning=no
DefaultGroupName=LDQ远程
AllowNoIcons=yes
DisableProgramGroupPage=yes
PrivilegesRequired=admin
UsedUserAreasWarning=no
#if MyArch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#else
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#endif
SetupIconFile={#MyRepoRoot}\tools\ldq-remote\assets\ldq-remote.ico
UninstallDisplayIcon={app}\ldq-remote.exe
UninstallDisplayName=LDQ远程 {#MyAppVersionTag}
OutputDir={#MyRepoRoot}\dist
OutputBaseFilename=ldq-remote-{#MyAppVersionTag}-windows-{#MyArch}-setup
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
VersionInfoVersion={#MyWinVer}
VersionInfoCompany=LDQ
VersionInfoProductName=LDQ远程
VersionInfoDescription=LDQ远程安装程序
CloseApplications=force
CloseApplicationsFilter=ldq-remote.exe,ldq-remote-viewer.exe,ldq-remote-streamer.exe
RestartApplications=no

[Languages]
Name: "chinesesimplified"; MessagesFile: "compiler:Default.isl,{#MyRepoRoot}\tools\installer\ChineseSimplified.isl"

[Messages]
BeveledLabel=LDQ远程 {#MyAppVersionTag}

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"
Name: "autostart"; Description: "开机后自动运行"; Flags: unchecked

[Files]
Source: "{#MyRepoRoot}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyRepoRoot}\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ldq-remote.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ldq-remote-service.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ldq-remote-streamer.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ldq-remote-viewer.exe"; DestDir: "{app}"; Flags: ignoreversion
#if MyArch == "amd64"
Source: "{#MyStageDir}\vdd\*"; DestDir: "{app}\vdd"; Flags: ignoreversion recursesubdirs createallsubdirs
#endif

[Icons]
Name: "{group}\LDQ远程"; Filename: "{app}\ldq-remote.exe"
Name: "{group}\卸载 LDQ远程"; Filename: "{uninstallexe}"
Name: "{autodesktop}\LDQ远程"; Filename: "{app}\ldq-remote.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "SOFTWARE\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "LdqRemoteDesktop"; ValueData: """{app}\ldq-remote.exe"" -minimized"; Tasks: autostart; Flags: uninsdeletevalue

[Run]
Filename: "{app}\ldq-remote.exe"; Description: "打开 LDQ远程主界面"; Flags: nowait postinstall skipifsilent runasoriginaluser

[Code]
var
  WasServiceInstalled: Boolean;
  WasServiceRunning: Boolean;
  WasTrayRunning: Boolean;
  HadAutostartBefore: Boolean;
  VddNeedsRestart: Boolean;
  ServiceStoppedForInstall: Boolean;
  PostInstallReached: Boolean;
  DetectedPortableDir: string;

function NeedRestart(): Boolean;
begin
  Result := VddNeedsRestart;
end;

function Win32GetCurrentProcessId: LongWord;
  external 'GetCurrentProcessId@kernel32.dll stdcall';
function Win32GetCurrentThreadId: LongWord;
  external 'GetCurrentThreadId@kernel32.dll stdcall';
function Win32GetModuleHandleNull(lpModuleName: LongWord): LongWord;
  external 'GetModuleHandleW@kernel32.dll stdcall';
function Win32GlobalFindAtom(lpString: string): Word;
  external 'GlobalFindAtomW@kernel32.dll stdcall';
function Win32MessageBox(hWnd: LongWord; lpText, lpCaption: string; uType: LongWord): Integer;
  external 'MessageBoxW@user32.dll stdcall';

function HasBrokenVclControlAtoms(var Detail: string): Boolean;
var
  Pid, Tid, HMod: LongWord;
  CtrlAtomName, WinAtomName: string;
  CtrlAtom, WinAtom: Word;
begin
  Pid := Win32GetCurrentProcessId();
  Tid := Win32GetCurrentThreadId();
  HMod := Win32GetModuleHandleNull(0);
  CtrlAtomName := 'Delphi' + Format('%.8x', [Pid]);
  WinAtomName := 'ControlOfs' + Format('%.8x%.8x', [HMod, Tid]);
  CtrlAtom := Win32GlobalFindAtom(CtrlAtomName);
  WinAtom := Win32GlobalFindAtom(WinAtomName);
  Detail := CtrlAtomName + '=' + IntToStr(CtrlAtom) + ', ' + WinAtomName + '=' + IntToStr(WinAtom);
  Result := (CtrlAtom = 0) or (WinAtom = 0);
end;

function GetAtomRetryCount: Integer;
var
  I: Integer;
  P, Prefix: string;
begin
  Result := 0;
  Prefix := '/LDQ-ATOM-RETRY=';
  for I := 1 to ParamCount do
  begin
    P := ParamStr(I);
    if Pos(Prefix, Uppercase(P)) = 1 then
    begin
      Result := StrToIntDef(Copy(P, Length(Prefix) + 1, Length(P) - Length(Prefix)), 0);
      Exit;
    end;
  end;
end;

function BuildAtomRetryParams(NextRetry: Integer): string;
var
  I: Integer;
  P: string;
begin
  Result := '';
  for I := 1 to ParamCount do
  begin
    P := ParamStr(I);
    if Pos('/LDQ-ATOM-RETRY=', Uppercase(P)) = 1 then
      Continue;
    if Result <> '' then
      Result := Result + ' ';
    Result := Result + AddQuotes(P);
  end;
  if Result <> '' then
    Result := Result + ' ';
  Result := Result + '/LDQ-ATOM-RETRY=' + IntToStr(NextRetry);
end;

function InitializeSetup(): Boolean;
var
  Detail, RetryParams: string;
  RetryCount, Rc, BoxRes: Integer;
begin
  Result := True;
  if not HasBrokenVclControlAtoms(Detail) then
    Exit;

  Log('Detected broken VCL control atoms at startup: ' + Detail);
  if WizardSilent then
    Exit;

  RetryCount := GetAtomRetryCount();
  if RetryCount < 2 then
  begin
    Sleep(150);
    RetryParams := BuildAtomRetryParams(RetryCount + 1);
    if Exec(ExpandConstant('{srcexe}'), RetryParams, '', SW_SHOWNORMAL, ewNoWait, Rc) then
    begin
      Result := False;
      Exit;
    end;
  end;

  BoxRes := Win32MessageBox(
    0,
    '安装程序界面控件初始化异常（Windows 全局原子注册失败：' + Detail + '），继续运行会导致选项无法显示且按钮无响应。' + #13#10#13#10 +
    '点击“重试”重新启动安装程序，或点击“取消”退出。',
    'LDQ远程 安装程序',
    $00010035
  );
  if BoxRes = 4 then
  begin
    RetryParams := BuildAtomRetryParams(0);
    Exec(ExpandConstant('{srcexe}'), RetryParams, '', SW_SHOWNORMAL, ewNoWait, Rc);
  end;
  Result := False;
end;

function ExtractExePathFromCommandLine(const RawCmd: string): string;
var
  S, LowerS: string;
  QuoteEnd, ExePos, ScanPos: Integer;
  Ch: Char;
begin
  Result := '';
  S := Trim(RawCmd);
  if S = '' then
    Exit;

  if S[1] = '"' then
  begin
    Delete(S, 1, 1);
    QuoteEnd := Pos('"', S);
    if QuoteEnd > 1 then
      Result := Trim(Copy(S, 1, QuoteEnd - 1));
    Exit;
  end;

  LowerS := Lowercase(S);
  ScanPos := 1;
  while ScanPos <= Length(LowerS) do
  begin
    ExePos := Pos('.exe', Copy(LowerS, ScanPos, Length(LowerS) - ScanPos + 1));
    if ExePos = 0 then
      Break;
    ExePos := ScanPos + ExePos - 1;
    if ExePos + 3 = Length(S) then
    begin
      Result := S;
      Exit;
    end;
    Ch := S[ExePos + 4];
    if (Ch = ' ') or (Ch = #9) then
    begin
      Result := Trim(Copy(S, 1, ExePos + 3));
      Exit;
    end;
    ScanPos := ExePos + 4;
  end;
  Result := S;
end;

function TryDetectPortableDirFromService(const ServiceKeyName: string): string;
var
  RawImagePath, ExePath, DirPath: string;
begin
  Result := '';
  if not RegQueryStringValue(HKEY_LOCAL_MACHINE, 'SYSTEM\CurrentControlSet\Services\' + ServiceKeyName, 'ImagePath', RawImagePath) then
    Exit;
  ExePath := ExtractExePathFromCommandLine(RawImagePath);
  if ExePath = '' then
    Exit;
  DirPath := RemoveBackslashUnlessRoot(ExtractFileDir(ExePath));
  if (DirPath <> '') and DirExists(DirPath) then
  begin
    if FileExists(DirPath + '\ldq-remote-service.exe') or FileExists(DirPath + '\ldq-remote.exe') or FileExists(DirPath + '\ldq-tunnel.exe') then
      Result := DirPath;
  end;
end;

function TryDetectPortableDirFromAutostart: string;
var
  RawCmd, ExePath, DirPath: string;
begin
  Result := '';
  if not RegQueryStringValue(HKEY_CURRENT_USER, 'SOFTWARE\Microsoft\Windows\CurrentVersion\Run', 'LdqRemoteDesktop', RawCmd) then
    Exit;
  ExePath := ExtractExePathFromCommandLine(RawCmd);
  if ExePath = '' then
    Exit;
  DirPath := RemoveBackslashUnlessRoot(ExtractFileDir(ExePath));
  if (DirPath <> '') and DirExists(DirPath) and FileExists(DirPath + '\ldq-remote.exe') then
    Result := DirPath;
end;

function GetDefaultInstallDir(Param: string): string;
var
  Cand: string;
begin
  if DetectedPortableDir = '' then
  begin
    Cand := TryDetectPortableDirFromService('LdqRemoteService');
    if Cand = '' then
      Cand := TryDetectPortableDirFromService('LdqTunnelService');
    if Cand = '' then
      Cand := TryDetectPortableDirFromAutostart;
    DetectedPortableDir := Cand;
  end;

  if DetectedPortableDir <> '' then
    Result := DetectedPortableDir
  else
    Result := ExpandConstant('{autopf}\LDQ Remote');
end;

function IsProcessRunning(const ExeName: string): Boolean;
var
  Rc: Integer;
begin
  Result := Exec('cmd.exe', '/c tasklist /FI "IMAGENAME eq ' + ExeName + '" /NH | find /I "' + ExeName + '"', '', SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0);
end;

function IsServiceActive(const SvcName: string): Boolean;
var
  Rc: Integer;
begin
  Result := Exec('cmd.exe', '/c sc query ' + SvcName + ' | findstr /C:"RUNNING" /C:"START_PENDING" /C:"STOP_PENDING"', '', SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0);
end;

procedure StopServiceBestEffort(const SvcName: string);
var
  Rc, Tries: Integer;
begin
  Exec('sc.exe', 'stop ' + SvcName, '', SW_HIDE, ewWaitUntilTerminated, Rc);
  for Tries := 1 to 40 do
  begin
    if not IsServiceActive(SvcName) then
      Break;
    Sleep(500);
  end;
  Sleep(400);
end;

function AnyDesktopOrChildProcessRunning: Boolean;
begin
  Result :=
    IsProcessRunning('ldq-remote.exe') or
    IsProcessRunning('ldq-remote-viewer.exe') or
    IsProcessRunning('ldq-remote-streamer.exe') or
    ((not IsServiceActive('LdqRemoteService')) and IsProcessRunning('ldq-remote-service.exe'));
end;

procedure KillDesktopAndChildProcesses;
var
  Rc, Tries: Integer;
begin
  Exec('taskkill.exe', '/F /IM ldq-remote.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
  Exec('taskkill.exe', '/F /IM ldq-remote-viewer.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
  Exec('taskkill.exe', '/F /IM ldq-remote-streamer.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
  if (not IsServiceActive('LdqRemoteService')) and IsProcessRunning('ldq-remote-service.exe') then
    Exec('taskkill.exe', '/F /IM ldq-remote-service.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);

  // Wait until Windows finishes tearing down all killed processes (including D3D/MFT handles in ldq-remote-viewer)
  // before Inno Setup Restart Manager scans locked files.
  for Tries := 1 to 40 do
  begin
    if not AnyDesktopOrChildProcessRunning then
      Break;
    Sleep(180);
    if (Tries mod 5) = 0 then
    begin
      if IsProcessRunning('ldq-remote.exe') then
        Exec('taskkill.exe', '/F /IM ldq-remote.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
      if IsProcessRunning('ldq-remote-viewer.exe') then
        Exec('taskkill.exe', '/F /IM ldq-remote-viewer.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
      if IsProcessRunning('ldq-remote-streamer.exe') then
        Exec('taskkill.exe', '/F /IM ldq-remote-streamer.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
      if (not IsServiceActive('LdqRemoteService')) and IsProcessRunning('ldq-remote-service.exe') then
        Exec('taskkill.exe', '/F /IM ldq-remote-service.exe /T', '', SW_HIDE, ewWaitUntilTerminated, Rc);
    end;
  end;
  Sleep(400);
end;

function LaunchDesktopClient(const Params: string): Boolean;
var
  Rc: Integer;
  SvcExe, LaunchArgs, AppDir: string;
begin
  SvcExe := ExpandConstant('{app}\ldq-remote-service.exe');
  AppDir := ExpandConstant('{app}');
  if Trim(Params) <> '' then
    LaunchArgs := 'desktop-launch ' + Params
  else
    LaunchArgs := 'desktop-launch';
  Result := ExecAsOriginalUser(SvcExe, LaunchArgs, AppDir, SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0);
  if not Result then
    Result := Exec(SvcExe, LaunchArgs, AppDir, SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Rc: Integer;
  OldRunVal, OldSvcExe: string;
begin
  WasServiceInstalled := False;
  WasServiceRunning := False;
  WasTrayRunning := IsProcessRunning('ldq-remote.exe');
  HadAutostartBefore := RegQueryStringValue(HKEY_CURRENT_USER, 'SOFTWARE\Microsoft\Windows\CurrentVersion\Run', 'LdqRemoteDesktop', OldRunVal) and (Trim(OldRunVal) <> '');
  VddNeedsRestart := False;
  ServiceStoppedForInstall := False;
  PostInstallReached := False;

  OldSvcExe := ExpandConstant('{app}\ldq-remote-service.exe');
  if FileExists(OldSvcExe) and (IsServiceActive('LdqRemoteService') or IsProcessRunning('ldq-remote-service.exe')) then
    Exec(OldSvcExe, 'service notify-updating', '', SW_HIDE, ewWaitUntilTerminated, Rc);

  if Exec('sc.exe', 'query LdqRemoteService', '', SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0) then
  begin
    WasServiceInstalled := True;
    if IsServiceActive('LdqRemoteService') then
    begin
      WasServiceRunning := True;
      ServiceStoppedForInstall := True;
    end;
    StopServiceBestEffort('LdqRemoteService');
  end;

  if Exec('sc.exe', 'query LdqTunnelService', '', SW_HIDE, ewWaitUntilTerminated, Rc) and (Rc = 0) then
  begin
    if not WasServiceInstalled then
      WasServiceInstalled := True;
    if IsServiceActive('LdqTunnelService') then
    begin
      WasServiceRunning := True;
      ServiceStoppedForInstall := True;
    end;
    StopServiceBestEffort('LdqTunnelService');
  end;

  KillDesktopAndChildProcesses;
  Result := '';
end;

function IsLaunchGuiChecked: Boolean;
var
  I: Integer;
begin
  Result := False;
  if WizardForm = nil then
    Exit;
  if WizardForm.RunList = nil then
    Exit;
  for I := 0 to WizardForm.RunList.Items.Count - 1 do
  begin
    if WizardForm.RunList.Checked[I] then
    begin
      Result := True;
      Exit;
    end;
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Rc: Integer;
  SyncArgs, RunVal: string;
begin
  if CurStep = ssPostInstall then
  begin
    if not Exec(ExpandConstant('{app}\ldq-remote-service.exe'), 'vdd install -if-missing', '', SW_HIDE, ewWaitUntilTerminated, Rc) then
    begin
      if not WizardSilent then
        MsgBox('主程序已安装完成，但未能自动启动虚拟显示器驱动安装。' #13#10 '您稍后可在「LDQ远程 -> 高级设置」中点击「安装 / 修复驱动」完成安装。', mbInformation, MB_OK);
    end
    else if Rc = 3010 then
    begin
      VddNeedsRestart := True;
    end
    else if Rc <> 0 then
    begin
      if not WizardSilent then
      begin
        #if MyArch == "arm64"
        MsgBox('主程序已安装完成，但虚拟显示器驱动未能自动安装（错误码 ' + IntToStr(Rc) + '，Windows ARM64 需开启测试模式或禁用驱动强制签名）。' #13#10 '您稍后可在「LDQ远程 -> 高级设置」中点击「安装 / 修复驱动」按向导完成授权。', mbInformation, MB_OK);
        #else
        MsgBox('主程序已安装完成，但虚拟显示器驱动未能自动安装（错误码 ' + IntToStr(Rc) + '）。' #13#10 '若此前刚卸载过旧版驱动或正在等待系统更新，请先重启一次电脑，再打开「LDQ远程 -> 高级设置」点击「安装 / 修复驱动」。', mbInformation, MB_OK);
        #endif
      end;
    end;

    if HadAutostartBefore and (not WizardIsTaskSelected('autostart')) then
    begin
      RunVal := '"' + ExpandConstant('{app}\ldq-remote.exe') + '" -minimized';
      RegWriteStringValue(HKEY_CURRENT_USER, 'SOFTWARE\Microsoft\Windows\CurrentVersion\Run', 'LdqRemoteDesktop', RunVal);
    end;

    if WasServiceInstalled then
    begin
      if WasServiceRunning then
        SyncArgs := 'service sync-installed -start=true'
      else
        SyncArgs := 'service sync-installed -start=false';
      if (not Exec(ExpandConstant('{app}\ldq-remote-service.exe'), SyncArgs, '', SW_HIDE, ewWaitUntilTerminated, Rc)) or (Rc <> 0) then
      begin
        if not WizardSilent then
          MsgBox('后台服务配置同步或启动未完成（错误码 ' + IntToStr(Rc) + '），请在打开 LDQ远程 后点击「开启被控」。', mbError, MB_OK);
      end;
    end
    else
    begin
      // Fresh installation: auto-generate random token, add & mount free P2P nodes, and install+start service.
      // Non-fatal if offline; desktop app retries cleanly on first launch.
      Exec(ExpandConstant('{app}\ldq-remote-service.exe'), 'service bootstrap-default -timeout-sec=10 -start=true', '', SW_HIDE, ewWaitUntilTerminated, Rc);
    end;
    PostInstallReached := True;

    if WizardSilent then
      LaunchDesktopClient('-minimized');
  end
  else if CurStep = ssDone then
  begin
    if (not WizardSilent) and (not VddNeedsRestart) and WasTrayRunning and (not IsLaunchGuiChecked) and (not IsProcessRunning('ldq-remote.exe')) then
      LaunchDesktopClient('-minimized');
  end;
end;

procedure DeinitializeSetup();
var
  Rc: Integer;
begin
  if ServiceStoppedForInstall and (not PostInstallReached) then
  begin
    if not IsServiceActive('LdqRemoteService') then
    begin
      if (not Exec('sc.exe', 'start LdqRemoteService', '', SW_HIDE, ewWaitUntilTerminated, Rc)) or (Rc <> 0) then
        Exec('sc.exe', 'start LdqTunnelService', '', SW_HIDE, ewWaitUntilTerminated, Rc);
    end;
    if WasTrayRunning and (not IsProcessRunning('ldq-remote.exe')) then
      LaunchDesktopClient('-minimized');
  end;
end;

function ExtractStateDirFromServiceImagePath(const RawCmd: string): string;
var
  LowerS, Rest: string;
  FlagPos, QuotePos, SpacePos: Integer;
begin
  Result := '';
  LowerS := Lowercase(RawCmd);
  FlagPos := Pos('-state-dir=', LowerS);
  if FlagPos = 0 then
    Exit;
  Rest := Trim(Copy(RawCmd, FlagPos + Length('-state-dir='), Length(RawCmd) - FlagPos - Length('-state-dir=') + 1));
  if Rest = '' then
    Exit;
  if Rest[1] = '"' then
  begin
    Delete(Rest, 1, 1);
    QuotePos := Pos('"', Rest);
    if QuotePos > 1 then
      Result := Trim(Copy(Rest, 1, QuotePos - 1));
    Exit;
  end;
  SpacePos := Pos(' ', Rest);
  if SpacePos > 0 then
    Result := Trim(Copy(Rest, 1, SpacePos - 1))
  else
    Result := Rest;
end;

function TryDetectServiceStateDir(const ServiceKeyName: string): string;
var
  RawImagePath: string;
begin
  Result := '';
  if RegQueryStringValue(HKEY_LOCAL_MACHINE, 'SYSTEM\CurrentControlSet\Services\' + ServiceKeyName, 'ImagePath', RawImagePath) then
    Result := ExtractStateDirFromServiceImagePath(RawImagePath);
end;

function IsSafeLdqDataDir(const DirPath: string): Boolean;
var
  Clean, LowerName: string;
begin
  Result := False;
  Clean := RemoveBackslashUnlessRoot(Trim(DirPath));
  if (Length(Clean) < 8) or (not DirExists(Clean)) then
    Exit;
  LowerName := Lowercase(ExtractFileName(Clean));
  Result := (LowerName = 'ldq-remote') or (LowerName = 'ldq-tunnel') or
            (LowerName = 'ldq-remote.exe') or (LowerName = 'ldq-tunnel.exe');
end;

procedure TryDeleteLdqDataDir(const DirPath: string);
var
  Clean: string;
begin
  Clean := RemoveBackslashUnlessRoot(Trim(DirPath));
  if IsSafeLdqDataDir(Clean) then
    DelTree(Clean, True, True, True);
end;

procedure TryDeleteStateDirAndSiblings(const StateDir: string);
var
  Clean, ParentDir: string;
begin
  Clean := RemoveBackslashUnlessRoot(Trim(StateDir));
  if Clean = '' then
    Exit;
  TryDeleteLdqDataDir(Clean);
  ParentDir := RemoveBackslashUnlessRoot(ExtractFileDir(Clean));
  if (ParentDir <> '') and (Length(ParentDir) >= 3) then
  begin
    TryDeleteLdqDataDir(ParentDir + '\ldq-remote');
    TryDeleteLdqDataDir(ParentDir + '\ldq-tunnel');
    TryDeleteLdqDataDir(ParentDir + '\ldq-remote.exe');
    TryDeleteLdqDataDir(ParentDir + '\ldq-tunnel.exe');
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Rc: Integer;
  SvcStateDir1, SvcStateDir2: string;
begin
  if CurUninstallStep = usUninstall then
  begin
    SvcStateDir1 := TryDetectServiceStateDir('LdqRemoteService');
    SvcStateDir2 := TryDetectServiceStateDir('LdqTunnelService');

    Exec(ExpandConstant('{app}\ldq-remote-service.exe'), 'service uninstall', '', SW_HIDE, ewWaitUntilTerminated, Rc);
    KillDesktopAndChildProcesses;
    RegDeleteValue(HKEY_CURRENT_USER, 'SOFTWARE\Microsoft\Windows\CurrentVersion\Run', 'LdqRemoteDesktop');

    if not UninstallSilent then
    begin
      if MsgBox('是否同时清除已保存的配对设备、安全证书、连接配置与日志？' #13#10 '选择"否"可在下次重装后免扫码直接连接。', mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then
      begin
        TryDeleteStateDirAndSiblings(SvcStateDir1);
        TryDeleteStateDirAndSiblings(SvcStateDir2);
        TryDeleteStateDirAndSiblings(ExpandConstant('{commonappdata}\ldq-remote'));
        TryDeleteStateDirAndSiblings(ExpandConstant('{userappdata}\ldq-remote'));
        TryDeleteStateDirAndSiblings(ExpandConstant('{localappdata}\ldq-remote'));
      end;

      if MsgBox('是否同时卸载虚拟显示器驱动（VDD）？' #13#10 '若暂无其他工具使用它，可选择"是"一并移除。', mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then
        Exec(ExpandConstant('{app}\ldq-remote-service.exe'), 'vdd uninstall', '', SW_HIDE, ewWaitUntilTerminated, Rc);
    end;
  end;
end;
