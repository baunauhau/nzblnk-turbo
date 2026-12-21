-- nzblnk-turbo.app: macOS hands an nzblnk link to an app as an Apple Event, not as a
-- command line argument. This applet receives it and runs the program (in
-- Contents/Resources) in a Terminal window, where its progress and questions show.

on open location theURL
	runInTerminal(quoted form of theURL)
end open location

-- opened by double click: install (register the app as the nzblnk handler, set up the
-- configuration)
on run
	runInTerminal("--install")
end run

on runInTerminal(args)
	set exe to POSIX path of (path to resource "nzblnk-turbo")
	tell application "Terminal"
		activate
		do script "exec " & quoted form of exe & " " & args
	end tell
end runInTerminal
