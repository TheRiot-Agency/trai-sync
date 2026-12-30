; The Windows installer of TRAi Sync (Inno Setup 6). It installs for the current user and needs no
; administrator password. It uses the same folder as install.ps1, so it also updates a copy that
; the PowerShell command installed.
;
; Build the two trai-sync-windows-*.exe files into dist\ first (see README, "For developers"), then:
;   ISCC.exe /DAppVersion=0.2.0 install\windows\trai-sync.iss
; The result is dist\TRAi-Sync-Setup.exe. Build in a folder with a short path: ISCC cannot open a file
; with a path of more than 260 characters.

#ifndef AppVersion
  #error Give the version: ISCC /DAppVersion=0.2.0
#endif
; The same version with numbers only, for a tag such as v1.2.3-rc1.
#ifndef FileVersion
  #define FileVersion AppVersion
#endif

[Setup]
; Never change AppId: Windows uses it to know that a new version replaces the old one.
AppId={{6E0B7C1D-3B5F-4D0A-9C57-2F1A8D94E6B3}
AppName=TRAi Sync
AppVersion={#AppVersion}
AppVerName=TRAi Sync {#AppVersion}
AppPublisher=TheRiot Agency
AppPublisherURL=https://www.theriot.agency
AppSupportURL=https://share.theriot.agency/e/install
AppCopyright=© TheRiot Agency
VersionInfoVersion={#FileVersion}
VersionInfoDescription=TRAi Sync Setup
VersionInfoProductName=TRAi Sync
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible or arm64
ArchitecturesInstallIn64BitMode=x64compatible or arm64
MinVersion=10.0
DefaultDirName={localappdata}\Programs\trai-sync
DisableDirPage=yes
DisableProgramGroupPage=yes
DisableWelcomePage=no
ChangesEnvironment=yes
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
WizardImageFile=wizard-1x.bmp,wizard-2x.bmp
WizardSmallImageFile=wizard-small-1x.bmp,wizard-small-2x.bmp
SetupIconFile=trai-sync.ico
UninstallDisplayName=TRAi Sync
UninstallDisplayIcon={app}\trai-sync.exe
OutputDir=..\..\dist
OutputBaseFilename=TRAi-Sync-Setup

[Messages]
WelcomeLabel2=TRAi Sync keeps the footage that TheRiot Agency shares with you on your computer, and sends your project folder back.%n%nYou do not need an administrator password.
FinishedHeadingLabel=TRAi Sync is installed
FinishedLabelNoIcons=Next: sign in to TRA Work. On My Tasks, select Get a setup code.%n%nThen open TRAi Sync from the Start menu and type:%n%ntrai-sync setup <your code>
FinishedLabel=Next: sign in to TRA Work. On My Tasks, select Get a setup code.%n%nThen open TRAi Sync from the Start menu and type:%n%ntrai-sync setup <your code>
ConfirmUninstall=Remove TRAi Sync from this computer?%n%nYour footage, your project folder and your sync settings stay.

[Files]
Source: "..\..\dist\trai-sync-windows-amd64.exe"; DestDir: "{app}"; DestName: "trai-sync.exe"; Flags: ignoreversion; Check: not IsArm64
Source: "..\..\dist\trai-sync-windows-arm64.exe"; DestDir: "{app}"; DestName: "trai-sync.exe"; Flags: ignoreversion; Check: IsArm64

[Icons]
; TRAi Sync is a command. The shortcut opens a window that shows the commands and stays open.
Name: "{autoprograms}\TRAi Sync"; Filename: "{cmd}"; Parameters: "/k title TRAi Sync&& ""{app}\trai-sync.exe"" help"; WorkingDir: "{%USERPROFILE}"; IconFilename: "{app}\trai-sync.exe"; Comment: "Sync footage and project files with TheRiot Agency"

[UninstallDelete]
; Setup does not remove a folder that install.ps1 made. Remove it only when it is empty.
Type: dirifempty; Name: "{app}"

[Code]
const
  EnvKey = 'Environment';

{ The PATH of the user without the folder Dir. Each other entry stays as it is. }
function PathWithout(const Path, Dir: String): String;
var
  Rest, Part: String;
  P: Integer;
begin
  Result := '';
  Rest := Path;
  while Rest <> '' do begin
    P := Pos(';', Rest);
    if P = 0 then begin
      Part := Rest;
      Rest := '';
    end else begin
      Part := Copy(Rest, 1, P - 1);
      Rest := Copy(Rest, P + 1, Length(Rest));
    end;
    if (Part <> '') and (CompareText(RemoveBackslashUnlessRoot(Part), Dir) <> 0) then begin
      if Result <> '' then
        Result := Result + ';';
      Result := Result + Part;
    end;
  end;
end;

function HasDir(const Path, Dir: String): Boolean;
begin
  Result := Pos(';' + Lowercase(Dir) + ';', ';' + Lowercase(Path) + ';') > 0;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Path, Dir: String;
begin
  if CurStep <> ssPostInstall then
    exit;
  Dir := ExpandConstant('{app}');
  if not RegQueryStringValue(HKCU, EnvKey, 'Path', Path) then begin
    { No value is normal. A value that cannot be read must not be replaced. }
    if RegValueExists(HKCU, EnvKey, 'Path') then begin
      Log('PATH cannot be read. It was not changed.');
      exit;
    end;
    Path := '';
  end;
  if HasDir(Path, Dir) then
    exit;
  if (Path <> '') and (Path[Length(Path)] <> ';') then
    Path := Path + ';';
  RegWriteExpandStringValue(HKCU, EnvKey, 'Path', Path + Dir);
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Path, Dir: String;
begin
  if CurUninstallStep <> usPostUninstall then
    exit;
  Dir := ExpandConstant('{app}');
  if RegQueryStringValue(HKCU, EnvKey, 'Path', Path) and HasDir(Path, Dir) then
    RegWriteExpandStringValue(HKCU, EnvKey, 'Path', PathWithout(Path, Dir));
end;
