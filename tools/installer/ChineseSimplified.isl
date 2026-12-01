; *** LDQ Remote Inno Setup 6 简体中文语言文件 (基于 Inno Setup 6.5+ Default.isl) ***

[LangOptions]
LanguageName=简体中文
LanguageID=$0804
LanguageCodePage=936
DialogFontName=Microsoft YaHei UI
DialogFontSize=9
WelcomeFontName=Microsoft YaHei UI
WelcomeFontSize=14

[Messages]
SetupAppTitle=安装程序
SetupWindowTitle=安装 - %1
UninstallAppTitle=卸载
UninstallAppFullTitle=卸载 %1

InformationTitle=提示
ConfirmTitle=确认
ErrorTitle=错误

SetupLdrStartupMessage=即将安装 %1，是否继续？
LdrCannotCreateTemp=无法创建临时文件，安装已中止
LdrCannotExecTemp=无法在临时目录中执行文件，安装已中止
HelpTextNote=

LastErrorMessage=%1.%n%n错误代码 %2：%3
SetupFileMissing=安装目录中缺少文件 %1。请检查文件完整性或重新获取安装包。
SetupFileCorrupt=安装文件已损坏，请重新下载获取安装包。
SetupFileCorruptOrWrongVer=安装文件已损坏或与当前安装程序版本不兼容，请重新获取安装包。
InvalidParameter=命令行传入了无效参数：%n%n%1
SetupAlreadyRunning=安装程序已在运行中。
WindowsVersionNotSupported=此程序不支持当前运行的 Windows 系统版本。
WindowsServicePackRequired=此程序需要 %1 Service Pack %2 或更高版本。
NotOnThisPlatform=此程序无法在 %1 上运行。
OnlyOnThisPlatform=此程序必须在 %1 上运行。
OnlyOnTheseArchitectures=此程序仅支持安装于以下处理器架构的 Windows 系统：%n%n%1
WinVersionTooLowError=此程序需要 %1 %2 或更高版本。
WinVersionTooHighError=此程序无法安装在 %1 %2 或更高版本上。
AdminPrivilegesRequired=安装此程序需要以管理员身份运行。
PowerUserPrivilegesRequired=安装此程序需要管理员或 Power Users 权限。
SetupAppRunningError=检测到 %1 正在运行。%n%n请先关闭所有相关窗口和进程，然后点击“确定”继续，或点击“取消”退出。
UninstallAppRunningError=检测到 %1 正在运行。%n%n请先关闭所有相关窗口和进程，然后点击“确定”继续，或点击“取消”退出。

PrivilegesRequiredOverrideTitle=选择安装模式
PrivilegesRequiredOverrideInstruction=选择安装方式
PrivilegesRequiredOverrideText1=您可以选择为所有用户安装 %1（需要管理员权限），或仅为当前用户安装。
PrivilegesRequiredOverrideText2=您可以选择仅为当前用户安装 %1，或为所有用户安装（需要管理员权限）。
PrivilegesRequiredOverrideAllUsers=为所有用户安装(&A)
PrivilegesRequiredOverrideAllUsersRecommended=为所有用户安装(&A)（推荐）
PrivilegesRequiredOverrideCurrentUser=仅为我安装(&M)
PrivilegesRequiredOverrideCurrentUserRecommended=仅为我安装(&M)（推荐）

ErrorCreatingDir=无法创建目录“%1”
ErrorTooManyFilesInDir=无法在目录“%1”中创建文件，因为该目录下文件数量过多

ExitSetupTitle=退出安装
ExitSetupMessage=安装尚未完成。如果现在退出，程序将不会被安装或更新。%n%n您之后可以随时重新运行安装程序完成安装。%n%n确定要退出安装吗？
AboutSetupMenuItem=关于安装程序(&A)...
AboutSetupTitle=关于安装程序
AboutSetupMessage=%1 版本 %2%n%3%n%n%1 主页：%n%4
AboutSetupNote=
TranslatorNote=

ButtonBack=< 上一步(&B)
ButtonNext=下一步(&N) >
ButtonInstall=安装(&I)
ButtonOK=确定
ButtonCancel=取消
ButtonYes=是(&Y)
ButtonYesToAll=全是(&A)
ButtonNo=否(&N)
ButtonNoToAll=全否(&O)
ButtonFinish=完成(&F)
ButtonBrowse=浏览(&B)...
ButtonWizardBrowse=浏览(&R)...
ButtonNewFolder=新建文件夹(&M)

SelectLanguageTitle=选择安装语言
SelectLanguageLabel=请选择安装过程中使用的语言。

ClickNext=点击“下一步”继续，或点击“取消”退出安装。
BeveledLabel=
BrowseDialogTitle=浏览文件夹
BrowseDialogLabel=请在下方列表中选择一个文件夹，然后点击“确定”。
NewFolderName=新建文件夹

WelcomeLabel1=欢迎使用 [name] 安装向导
WelcomeLabel2=即将在您的电脑上安装或更新 [name/ver]。%n%n建议在继续前先关闭不需要的远程桌面连接窗口。

WizardPassword=密码验证
PasswordLabel1=此安装包受密码保护。
PasswordLabel3=请输入安装密码，然后点击“下一步”继续。密码区分大小写。
PasswordEditLabel=密码(&P)：
IncorrectPassword=您输入的密码不正确，请重试。

WizardLicense=许可协议
LicenseLabel=在继续前请先阅读以下重要信息。
LicenseLabel3=请阅读以下许可协议，您必须接受条款才能继续安装。
LicenseAccepted=我接受协议(&A)
LicenseNotAccepted=我不接受协议(&D)

WizardInfoBefore=重要提示
InfoBeforeLabel=在继续前请阅读以下重要信息。
InfoBeforeClickLabel=准备好继续安装后，请点击“下一步”。
WizardInfoAfter=完成说明
InfoAfterLabel=请阅读以下说明信息。
InfoAfterClickLabel=准备完成后，请点击“下一步”。

WizardUserInfo=用户信息
UserInfoDesc=请输入您的信息。
UserInfoName=用户名(&U)：
UserInfoOrg=组织(&O)：
UserInfoSerial=序列号(&S)：
UserInfoNameRequired=必须填写用户名。

WizardSelectDir=选择安装位置
SelectDirDesc=您希望将 [name] 安装到哪个目录？
SelectDirLabel3=安装程序将把 [name] 安装到以下文件夹（若本机已安装旧版或免安装版，将自动识别原目录用于直接更新）。
SelectDirBrowseLabel=点击“下一步”继续。如需安装到其他文件夹，请点击“浏览”。
DiskSpaceGBLabel=至少需要 [gb] GB 可用磁盘空间。
DiskSpaceMBLabel=至少需要 [mb] MB 可用磁盘空间。
CannotInstallToNetworkDrive=无法安装到网络驱动器。
CannotInstallToUNCPath=无法安装到 UNC 网络共享路径。
InvalidPath=请输入包含盘符的完整本地路径，例如：%n%nC:\Program Files\LDQ Remote
InvalidDrive=所选驱动器或路径不存在或不可访问，请重新选择。
DiskSpaceWarningTitle=磁盘空间不足
DiskSpaceWarning=安装至少需要 %1 KB 可用空间，但目标驱动器当前仅剩 %2 KB。%n%n确定要继续吗？
DirNameTooLong=文件夹名称或路径过长。
InvalidDirName=文件夹名称无效。
BadDirName32=文件夹名称不能包含以下字符：%n%n%1
DirExistsTitle=文件夹已存在
DirExists=文件夹：%n%n%1%n%n已经存在。是否继续安装并覆盖更新到该文件夹？
DirDoesntExistTitle=文件夹不存在
DirDoesntExist=文件夹：%n%n%1%n%n不存在。是否立即创建？

WizardSelectComponents=选择安装组件
SelectComponentsDesc=请选择需要安装的组件
SelectComponentsLabel2=勾选您要安装的组件，取消勾选不需要的组件，完成后点击“下一步”。
FullInstallation=完整安装
CompactInstallation=精简安装
CustomInstallation=自定义安装
NoUninstallWarningTitle=组件已存在
NoUninstallWarning=检测到电脑中已安装以下组件：%n%n%1%n%n取消勾选不会卸载这些已有组件，是否继续？
ComponentSize1=%1 KB
ComponentSize2=%1 MB
ComponentsDiskSpaceGBLabel=当前选择至少需要 [gb] GB 磁盘空间。
ComponentsDiskSpaceMBLabel=当前选择至少需要 [mb] MB 磁盘空间。

WizardSelectTasks=选择附加选项
SelectTasksDesc=同时执行哪些配置操作？
SelectTasksLabel2=请选择在安装 [name] 时一并执行的附加任务，完成后点击“下一步”。

WizardSelectProgramGroup=选择开始菜单文件夹
SelectStartMenuFolderDesc=在何处创建程序快捷方式？
SelectStartMenuFolderLabel3=将在以下“开始”菜单文件夹中创建程序快捷方式。
SelectStartMenuFolderBrowseLabel=点击“下一步”继续。如需更改文件夹，请点击“浏览”。
MustEnterGroupName=请输入文件夹名称。
GroupNameTooLong=文件夹名称或路径过长。
InvalidGroupName=文件夹名称无效。
BadGroupName=文件夹名称不能包含以下字符：%n%n%1
NoProgramGroupCheck2=不创建“开始”菜单文件夹(&D)

WizardReady=准备安装
ReadyLabel1=安装程序已就绪，即将开始在您的电脑上安装 [name]。
ReadyLabel2a=点击“安装”开始写入文件并配置运行环境；如需修改设置，请点击“上一步”。
ReadyLabel2b=点击“安装”开始写入文件并配置运行环境。
ReadyMemoUserInfo=用户信息：
ReadyMemoDir=安装目录：
ReadyMemoType=安装类型：
ReadyMemoComponents=已选组件：
ReadyMemoGroup=开始菜单文件夹：
ReadyMemoTasks=附加任务：

DownloadingLabel2=正在下载文件...
ButtonStopDownload=停止下载(&S)
StopDownload=确定要停止下载吗？
ErrorDownloadAborted=下载已中止
ErrorDownloadFailed=下载失败：%1 %2
ErrorDownloadSizeFailed=获取文件大小失败：%1 %2
ErrorProgress=无效进度：%1 / %2
ErrorFileSize=文件大小校验不符：期望 %1，实际 %2

ExtractingLabel=正在解压文件...
ButtonStopExtraction=停止解压(&S)
StopExtraction=确定要停止解压吗？
ErrorExtractionAborted=解压已中止
ErrorExtractionFailed=解压失败：%1

ArchiveIncorrectPassword=压缩包密码不正确
ArchiveIsCorrupted=压缩包已损坏
ArchiveUnsupportedFormat=不支持的压缩包格式

WizardPreparing=正在准备安装
PreparingDesc=正在准备为您的电脑安装 [name]...
PreviousInstallNotCompleted=此前某个程序的安装或卸载尚未完成，需要重启电脑后才能继续。%n%n重启后请再次运行本安装程序。
CannotContinue=安装无法继续，请点击“取消”退出。
ApplicationsFound=检测到以下程序正在占用待更新文件，建议允许安装程序自动关闭它们。
ApplicationsFound2=检测到以下程序正在占用待更新文件，建议允许安装程序自动关闭它们并在安装完成后按需重启。
CloseApplications=自动关闭相关程序(&A)
DontCloseApplications=不关闭相关程序(&D)
ErrorCloseApplications=未能自动关闭所有占用程序，建议先手动关闭相关窗口后再继续。
PrepareToInstallNeedsRestart=需要重启电脑以完成安装。请在重启后再次运行本安装程序。%n%n现在重启吗？

WizardInstalling=正在安装
InstallingLabel=正在安装或更新 [name]，请稍候...

FinishedHeadingLabel=完成 [name] 安装
FinishedLabelNoIcons=已在您的电脑上安装完成 [name]。
FinishedLabel=已在您的电脑上安装完成 [name]，可通过快捷方式启动桌面控制台。
ClickFinish=点击“完成”退出安装向导。
FinishedRestartLabel=需要重启电脑以完成 [name] 的安装。是否立即重启？
FinishedRestartMessage=需要重启电脑以完成 [name] 的安装。%n%n是否立即重启？
ShowReadmeCheck=查看说明文档
YesRadio=是，立即重启电脑(&Y)
NoRadio=否，稍后手动重启(&N)
RunEntryExec=启动 %1
RunEntryShellExec=查看 %1

ChangeDiskTitle=需要下一张磁盘
SelectDiskLabel2=请插入第 %1 张磁盘后点击“确定”。
PathLabel=路径(&P)：
FileNotInDir2=在“%2”中未找到文件“%1”。
SelectDirectoryLabel=请指定下一张磁盘的位置。

SetupAborted=安装未完成。%n%n请排查提示信息后重新运行安装程序。
AbortRetryIgnoreSelectAction=选择操作
AbortRetryIgnoreRetry=重试(&T)
AbortRetryIgnoreIgnore=忽略并继续(&I)
AbortRetryIgnoreCancel=取消安装
RetryCancelSelectAction=选择操作
RetryCancelRetry=重试(&T)
RetryCancelCancel=取消

StatusClosingApplications=正在关闭占用程序与后台服务...
StatusCreateDirs=正在创建安装目录...
StatusExtractFiles=正在写入程序文件...
StatusDownloadFiles=正在下载文件...
StatusCreateIcons=正在创建快捷方式...
StatusCreateIniEntries=正在写入配置...
StatusCreateRegistryEntries=正在写入系统注册表...
StatusRegisterFiles=正在注册组件...
StatusSavingUninstall=正在写入卸载信息...
StatusRunProgram=正在完成安装与服务同步...
StatusRestartingApplications=正在重启应用程序...
StatusRollback=正在回滚更改...

ErrorInternal2=内部错误：%1
ErrorFunctionFailedNoCode=%1 执行失败
ErrorFunctionFailed=%1 执行失败；错误码 %2
ErrorFunctionFailedWithMessage=%1 执行失败；错误码 %2。%n%3
ErrorExecutingProgram=无法执行程序：%n%1

ErrorRegOpenKey=打开注册表项失败：%n%1\%2
ErrorRegCreateKey=创建注册表项失败：%n%1\%2
ErrorRegWriteKey=写入注册表项失败：%n%1\%2
ErrorIniEntry=写入 INI 文件“%1”失败。

FileAbortRetryIgnoreSkipNotRecommended=跳过此文件(&S)（不推荐）
FileAbortRetryIgnoreIgnoreNotRecommended=忽略错误并继续(&I)（不推荐）
SourceIsCorrupted=源文件已损坏
SourceDoesntExist=源文件“%1”不存在
SourceVerificationFailed=源文件校验失败：%1
VerificationSignatureDoesntExist=签名文件“%1”不存在
VerificationSignatureInvalid=签名文件“%1”无效
VerificationKeyNotFound=签名文件“%1”使用了未知密钥
VerificationFileNameIncorrect=文件名校验不符
VerificationFileTagIncorrect=文件标记校验不符
VerificationFileSizeIncorrect=文件大小校验不符
VerificationFileHashIncorrect=文件哈希校验不符
ExistingFileReadOnly2=目标文件具有只读属性，无法覆盖。
ExistingFileReadOnlyRetry=清除只读属性并重试(&R)
ExistingFileReadOnlyKeepExisting=保留现有文件(&K)
ErrorReadingExistingDest=读取现有文件时发生错误：
FileExistsSelectAction=选择操作
FileExists2=目标文件已存在。
FileExistsOverwriteExisting=覆盖现有文件(&O)
FileExistsKeepExisting=保留现有文件(&K)
FileExistsOverwriteOrKeepAll=后续冲突均按此处理(&D)
ExistingFileNewerSelectAction=选择操作
ExistingFileNewer2=目标文件比当前安装包中的版本更新。
ExistingFileNewerOverwriteExisting=仍然覆盖(&O)
ExistingFileNewerKeepExisting=保留更新版本(&K)（推荐）
ExistingFileNewerOverwriteOrKeepAll=后续冲突均按此处理(&D)
ErrorChangingAttr=修改现有文件属性失败：
ErrorCreatingTemp=在目标目录创建临时文件失败：
ErrorReadingSource=读取源文件失败：
ErrorCopying=复制文件时出错：
ErrorDownloading=下载文件时出错：
ErrorExtracting=解压文件时出错：
ErrorReplacingExistingFile=替换现有文件失败（请检查是否仍有程序占用）：
ErrorRestartReplace=计划重启后替换文件失败：
ErrorRenamingTemp=在目标目录重命名临时文件失败：
ErrorRegisterServer=注册组件失败：%1
ErrorRegSvr32Failed=RegSvr32 退出码：%1
ErrorRegisterTypeLib=注册类型库失败：%1

UninstallDisplayNameMark=%1 (%2)
UninstallDisplayNameMarks=%1 (%2, %3)
UninstallDisplayNameMark32Bit=32位
UninstallDisplayNameMark64Bit=64位
UninstallDisplayNameMarkAllUsers=所有用户
UninstallDisplayNameMarkCurrentUser=当前用户

ErrorOpeningReadme=打开说明文档失败。
ErrorRestartingComputer=无法自动重启电脑，请手动重启。

UninstallNotFound=找不到文件“%1”，无法执行卸载。
UninstallOpenError=无法打开“%1”，无法执行卸载。
UninstallUnsupportedVer=卸载日志“%1”格式不被当前卸载程序识别，无法继续卸载。
UninstallUnknownEntry=卸载日志中存在未知记录 (%1)。
ConfirmUninstall=确定要从电脑中卸载 %1 及其运行组件吗？
UninstallOnlyOnWin64=此软件仅可在 64 位 Windows 上卸载。
OnlyAdminCanUninstall=此软件需要管理员权限才能卸载。
UninstallStatusLabel=正在卸载 %1，请稍候...
UninstalledAll=已成功卸载 %1。
UninstalledMost=%1 卸载完成，部分项目未能删除，您可按需手动清理。
UninstalledAndNeedsRestart=需要重启电脑以彻底完成 %1 的卸载。%n%n是否立即重启？
UninstallDataCorrupted=“%1”已损坏，无法完成卸载。

ConfirmDeleteSharedFileTitle=删除共享文件？
ConfirmDeleteSharedFile2=以下共享文件已不再被其他程序引用，是否一并删除？%n%n如不确定请保留，留存该文件不会影响系统。
SharedFileNameLabel=文件名：
SharedFileLocationLabel=位置：
WizardUninstalling=正在卸载
StatusUninstalling=正在卸载 %1...

ShutdownBlockReasonInstallingApp=正在安装 %1。
ShutdownBlockReasonUninstallingApp=正在卸载 %1。

[CustomMessages]
NameAndVersion=%1 %2
AdditionalIcons=快捷方式：
CreateDesktopIcon=创建桌面快捷方式(&D)
CreateQuickLaunchIcon=创建快速启动图标(&Q)
ProgramOnTheWeb=%1 主页
UninstallProgram=卸载 %1
LaunchProgram=运行 %1
AssocFileExtension=将 %2 文件关联到 %1(&A)
AssocingFileExtension=正在关联文件类型...
AutoStartProgramGroupDescription=启动项：
AutoStartProgram=开机自动运行 %1
AddonHostProgramNotFound=在所选目录中未找到 %1，是否仍要继续？
