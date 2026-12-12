# The Isle Dual Install For Legacy and Evrima

Free and open source, not tied to any server or mod. Play The Isle Evrima and The Isle Legacy without switching Steam branches again.

- **Steam keeps Evrima**, so Steam keeps updating it by itself. Play Evrima from Steam as always.
- **Legacy gets a folder of its own**, `steamapps\common\The Isle Legacy` next to Steam's folder, or a place you pick. Steam never
  touches it.
- **"The Isle Legacy" in your Steam library**: the program adds it, closes Steam with Steam's own exit link and starts it again,
  and it is there. A desktop shortcut is there too if you want it.
- **Settings and saves apart**: Legacy starts with `-saveddirsuffix=Legacy`, the game's own switch, so it keeps its settings, key
  bindings, saves and server favourites in `%LOCALAPPDATA%\TheIsle\Saved_Legacy`, and Evrima keeps `Saved`. The first time, your
  current ones are copied over so Legacy starts as you left it. Keep that switch in The Isle Legacy's launch options in Steam
  (right-click it > Properties): without it, Legacy uses Evrima's `Saved` again.
- **Mods**: pak mods stay in Legacy's own `Paks` folder. Ini mods for Legacy, such as changes to `Engine.ini`, now go in
  `%LOCALAPPDATA%\TheIsle\Saved_Legacy\Config\WindowsClient`; the ones you had in `Saved` are copied over the first time.

About 22 GB of extra disk space. Steam must be running (and signed in) to play either game.

## How it gets Legacy

The program looks at what your Steam has and shows the one install screen that fits, with Start and Cancel. The
screen shows the folder Legacy goes to in a text box (Change, beside it, opens a folder window in your Steam games folder) and
how much room the drives have, before anything is changed; Start with too little room changes
nothing and keeps you on that screen. A place on another drive takes a copy (every file's size checked) after the move, and only then is the old folder deleted.

| Steam has now | What happens on Start |
|---|---|
| Legacy | Steam's Legacy folder moves into its own folder: one rename, instant, nothing copied, so the old copy is gone at once. **Move Legacy Mods Over Too!** (ticked by default) takes your Legacy mods (`~mods`) along; untick it to delete them. Evrima mods in that folder (left from when Steam was on Evrima) are not for Legacy: they stay in Steam's folder for Evrima, whatever the box says. Then you close Steam when asked, the program sets Steam to Evrima and starts it, and Steam downloads Evrima by itself. If Steam is left open, or does not take that, you pick it: Library > right-click The Isle > Properties > Betas > `evrima`. |
| Evrima | The program gives your Steam one command (`steam.exe +download_depot 376210 376212 923669276770277096`, the same as typing it into Steam's console); Steam downloads Legacy next to Evrima with your account, and the program moves it into place. If no download has begun after three minutes, the command is put on your clipboard and Steam's console opens, so you can paste it yourself. If Steam closes or crashes during the download, the program starts it again and the download goes on. Evrima and its folder are not changed and not downloaded again. If you have Legacy in another folder already, press **I Already Have Legacy** and pick that folder: nothing is downloaded or moved, and it goes into your Steam library. |
| Nothing | It opens Steam's install page for The Isle (Steam installs Legacy first), then goes on as in the first row. |

Run it again any time. If Legacy is there but not in your Steam library, the program adds it (with Steam open it asks first). **Repair The Isle Legacy** puts back what is missing (the file Legacy needs to find Steam, the Steam library entry
and its launch option, Legacy's settings folder) and can reset Legacy's settings (the old ones are set aside, not deleted) or
download Legacy again through Steam (mods kept). **Uninstall The Isle Legacy** deletes only the Legacy folder, never Steam's own
The Isle, and not a folder you picked yourself that has other folders in it besides the game's.

## What it never does

- **Never asks for your Steam login or password.** Steam's own windows ask when they must; this program never sees them.
- **Never downloads anything.** It has no network code at all (a test checks that nothing in it can open a connection). Legacy comes
  from your own Steam.
- **Touches Steam's own files in three named places only**, each started from the main screen:
  - Steam's Legacy folder is moved, whole, into its own folder.
  - Its list of Non-Steam games (`userdata\<account>\config\shortcuts.vdf`) gets the one "The Isle Legacy" entry. Steam reads that
    list when it starts, so with Steam open the program closes Steam (Steam's own `steam://exit` link) and starts it again at the
    end. When Steam has Legacy, Steam is closed before anything is moved, so Cancel while it closes changes nothing. If Steam is
    still open after about half a minute, it asks you to close it.
  - One line of Steam's record of the game (`steamapps\appmanifest_376210.acf`, the branch line `BetaKey`) is set to `evrima`, only
    while Steam is closed, so Steam downloads Evrima when it starts. It is the line Steam's own Betas pick writes.

  The old shortcuts file and the old record are kept next to the new ones as backups. The program keeps one note of its own:
  `%LOCALAPPDATA%\TheIsle\LegacyFolder.txt`, where Legacy is, so a later run finds it.
- **Never types or clicks for you.** The only command it gives Steam is the Legacy download above.
- **Never starts Evrima, and does nothing with any anti-cheat.**
- **Never deletes anything without your say**: the Legacy copy only after a yes that names it and its size, your Legacy mods only when
  you untick Move Legacy Mods Over Too!, and the old Legacy folder of a move to another drive or of Reinstall Legacy only once
  the new one is in place and checked. Evrima mods and your settings folders are never deleted.
- **Nothing of it runs while you play.** It is a setup tool; it is not installed anywhere.

## If Windows warns about this program

The program is new and not code-signed yet, so Windows SmartScreen may say "Windows protected your PC" (More info > Run anyway), or an
antivirus may be careful with it. Check that the file's SHA-256 matches the one published next to the download (`SHA256SUMS`), or build
it yourself from this source (below): the same source and Go version give the same bytes.

## For developers

```
powershell -File build.ps1                  reproducible build into dist\ (needs the Go version in go.mod)
go vet ./... ; go test ./...                the tests use made-up folders only; nothing reaches your Steam or game
go test -c -ldflags -H=windowsgui -o "dist/The Isle Dual Install Demo.exe" .
                                            the demo: the real windows on made-up folders and a pretend Steam
"The Isle Dual Install.exe" --survey        print what it finds (read only)
"The Isle Dual Install.exe" --console       the setup as questions in a terminal
```

To check a download: build it with `build.ps1` and compare `dist\SHA256SUMS` with the `SHA256SUMS` published next to the
download. The same lines mean the same bytes.

The window, the Steam shortcuts-file reader and writer and the copy engine come from the LegacyPlus updater (same authors, MIT).
MIT License, see `LICENSE`.
