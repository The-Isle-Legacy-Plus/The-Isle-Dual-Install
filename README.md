# The Isle Dual Install For Legacy and Evrima

Free and open source. Play The Isle Evrima and The Isle Legacy without switching Steam branches again.

This is a fan-made program. It is not affiliated with or endorsed by Afterthought LLC, the developers of The Isle.

**[Download the latest version](https://github.com/The-Isle-Legacy-Plus/The-Isle-Dual-Install/releases/latest)** | [All releases](https://github.com/The-Isle-Legacy-Plus/The-Isle-Dual-Install/releases)

- **Steam keeps Evrima:** this way Steam keeps updating Evrima by itself.
- **Legacy gets a folder of its own:** `steamapps\common\The Isle Legacy`, next to Steam's default folder, or a place you pick.
- **The Isle Legacy in your Steam library:** the program adds it as a non-Steam shortcut, with its own Legacy pictures, then restarts Steam so the
  shortcut shows up. You can get a desktop shortcut too.
- **Settings and saves stay separate:** Legacy uses `%LOCALAPPDATA%\TheIsle\Saved_Legacy`, and Evrima keeps the default `Saved`. The
  first time, your current settings and saves are copied over, so Legacy starts as you left it.

Keep `-saveddirsuffix=Legacy` in The Isle Legacy's launch options in Steam. Without it, Legacy uses Evrima's `Saved` folder again.

Steam must be running to play either game.

## How it works

The program checks which version of The Isle Steam has installed and goes from there. Before anything changes, it shows you where Legacy
will go and how much space your drives have. You can pick another folder. On another drive, the files are copied and checked before the
old ones are deleted.

- **If Steam has Legacy:** it moves Legacy into its own folder and switches Steam to Evrima, which Steam then downloads by itself. You
  choose whether your Legacy mods move too or get deleted.
- **If Steam has Evrima:** it tells Steam to download Legacy with your account, then moves Legacy into its own folder. The command it
  uses is `steam.exe +download_depot 376210 376212 923669276770277096`. Evrima isn't changed. If you already have Legacy in another
  folder, you can pick that instead, and nothing is downloaded or moved.
- **If Steam has neither:** it opens Steam's install page for The Isle. Once Steam has installed Legacy, it goes on as above.

It then adds Legacy to your Steam library and gives it its own settings folder.

You can run the program again at any time:

- **Repair The Isle Legacy** puts back anything that's missing, like the Steam shortcut or its launch option. It can also reset Legacy's
  settings or download Legacy again.
- **Uninstall The Isle Legacy** removes Legacy and its Steam shortcut. Evrima and your settings stay.

## What it changes in Steam

- **Steam's Legacy folder** is moved into its own folder.
- **Your list of non-Steam games** (`userdata\<account>\config\shortcuts.vdf`) gets one entry, The Isle Legacy.
- **The Isle's branch** (`BetaKey` in `steamapps\appmanifest_376210.acf`) is set to `evrima`, the same as picking it under Betas in
  Steam.
- **The pictures of The Isle Legacy** (`userdata\<account>\config\grid`) are made on your PC from Steam's own pictures of The Isle.
  Pictures you picked yourself stay.

Steam is closed while its files are changed, then started again. The old list and the old branch file are kept next to the new ones as
backups.

## What it never does

- **Never asks for your Steam login or password.**
- **Never downloads anything itself.** It has no network code. Legacy comes from your own Steam.
- **Never deletes Evrima, its mods or your settings.** Legacy and its mods are only deleted if you choose that.
- **Never starts Evrima or touches any anti-cheat.**

## If Windows warns about this program

Your browser may say the file "isn't commonly downloaded", because it's new. In Edge, click the three dots next to the download, then
**Keep**, then the small arrow next to **Delete**, then **Keep anyway**.

The program is new and not code-signed yet, so Windows may say "Windows protected your PC". Click **More info**, then **Run anyway**.
Your antivirus may warn you too. For trust and full transparency, this program is open source to ensure it has no malicious content.

To check that your download is the real one, run `Get-FileHash The-Isle-Dual-Install.exe` in PowerShell, in the folder you downloaded it
to. The result should match the one in `SHA256SUMS`, next to the download (capital letters don't matter).

## For developers

You don't need any of this to use the program.

- **Build it yourself:** install [Go 1.27.4](https://go.dev/dl/#go1.27.4), the programming language it's written in, then run `build.ps1`.
  It has to be that exact version. The file [go.mod](go.mod) says which one the program needs.
- **Run the tests:** `go test ./...`. They only use made-up folders and never touch your Steam or your game.
- **Check your download:** build it, then compare `dist\SHA256SUMS` with the `SHA256SUMS` next to the download. If they match, it's the
  same program.

MIT License, see [LICENSE](LICENSE).
