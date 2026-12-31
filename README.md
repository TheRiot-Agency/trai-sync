# TRAi Sync

The TRA editor sync helper, for Mac and Windows. The command is `trai-sync`.

When TRA works with you as an outside video editor, TRA shares a footage folder with you.
TRAi Sync keeps a copy of that footage on your computer. It also sends your project folder
(project files, exports, graphics) back to TRA. You do not upload anything by hand.

- Footage goes from TRA to you. Your project folder goes from you to TRA.
- TRAi Sync never deletes a file, on your computer or at TRA.
- When TRA changes a footage file that you did not change, your copy is replaced. When you changed
  your copy, the new version goes beside it, with "(TRA <date>)" in the name.
- When you change a project file, the new version goes to TRA. TRA keeps the older version.
- Caches and previews are not sent (Premiere media cache and peak files, After Effects disk cache,
  Resolve CacheClip, Final Cut render and proxy files) and no system files.

## 1. Install

You do not need an administrator password.

**Mac:** open Terminal and paste:

```sh
curl -fsSL https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/install.sh | sh
```

Or download [TRAi-Sync.pkg](https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/TRAi-Sync.pkg) and open it.

**Windows:** download [TRAi-Sync-Setup.exe](https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/TRAi-Sync-Setup.exe) and open it. The app is not signed yet, so
Windows can show a blue "Windows protected your PC" window. Check that the file came from this page,
then select **More info** and **Run anyway**.

Or open PowerShell and paste:

```powershell
irm https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/install.ps1 | iex
```

Then open a new Terminal or PowerShell window.

## 2. Set up your computer

1. Sign in to TRA Work and accept the terms.
2. On **My Tasks**, find the editor sync card and select **Get a setup code**.
3. Run the command with your code. The code works one time, for 15 minutes.

```sh
trai-sync setup ABCD-EFGH-JKMN
```

The footage goes to `TRAi Sync/<project name>/Footage` in your home folder. Put your project in
`TRAi Sync/<project name>/Project`. To use other folders:

```sh
trai-sync setup ABCD-EFGH-JKMN --footage "/Volumes/Edit SSD/Spring promo/Footage" --project "/Volumes/Edit SSD/Spring promo/Project"
```

The two folders must be separate: one cannot be inside the other.

## 3. Work

```sh
trai-sync pull     # download new and changed footage
trai-sync watch    # keep everything in sync while you work; stop with Ctrl+C
```

`watch` sends a changed project file after nothing wrote to it for one minute, so a render or a
save that is still going does not go half done. It looks for new footage every 5 minutes.

Other commands:

```sh
trai-sync push       # send your project folder one time
trai-sync status     # the sync, the two folders, and what was sent
trai-sync folders    # show or change the two folders
trai-sync forget     # remove a sync from this computer (your files stay)
```

A stopped download or upload continues at the next run. When the sync ends, or TRA stops it,
TRAi Sync stops and tells you. Your files stay on your computer.

For help, ask your TRA contact.

## For developers

- Go, no outside modules. `go test ./...`. The S3 signing (`sigv4.go`) is checked against the
  example in the AWS Signature Version 4 documents.
- The server is files-broker in `TheRiot-Agency/trai-brokers`: routes `/e/v1/*` on
  share.theriot.agency. The plan is `EDITOR_SYNC_PLAN.md` in `TheRiot-Agency/tra-workspace`.
- The device token is kept in the user's config folder (`config.json`, mode 0600), not in the
  system keychain. The Mac installer is signed; the Windows files are not signed yet.
- A tag `v*` makes a release (`.github/workflows/release.yml`) with the builds, the Windows installer,
  `SHA256SUMS` and the two install scripts. The install scripts check the SHA-256 of the download.
- The Windows installer is `install/windows/trai-sync.iss` (Inno Setup 6.7.3). `go run ./tools/winres`
  makes the icon and version details of the .exe. `install/windows/make-art.ps1` makes the icon and the
  setup pictures from the TRA app icon, for Windows and Mac. To build the Windows installer: run
  winres, build the two Windows files into `dist`, then run
  `ISCC /DAppVersion=0.2.0 install\windows\trai-sync.iss`.
- `install/mac/build-pkg.sh` builds the Mac installer on a Mac, not signed. A release uses
  `install/mac/sign-and-notarize.sh`, which signs it with the Developer ID certificates of TRA and has
  Apple check it. The top of that file lists the five repository secrets it needs. When one is missing,
  or Apple refuses the installer, there is no release. To try the secrets with no release, run the
  `mac-signing-test` workflow by hand.
- No secret is in the files of this repository.
