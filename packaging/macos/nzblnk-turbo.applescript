-- nzblnk-turbo.app: macOS hands an nzblnk link to an app as an Apple Event, not as a
-- command line argument. This applet receives it and runs the program (in
-- Contents/Resources) in a Terminal window, where its progress and questions show.

on open location theURL
	runInTerminal(quoted form of theURL)
end open location

-- opened by double click: the first time install (register the app as the nzblnk
-- handler, set up the configuration); later a small menu: the index, config, logs,
-- updates, set up again, uninstall
on run
	set exe to POSIX path of (path to resource "nzblnk-turbo")
	set conf to POSIX path of (path to application support from user domain) & "nzblnk-turbo/nzblnk-turbo.conf"
	try
		do shell script "test -f " & quoted form of conf
	on error
		runInTerminal("--install")
		return
	end try
	set v to do shell script quoted form of exe & " --version | sed 's/^ *//'"
	set choices to {"Open the index (a page in your browser)", "Open config", "Open logs", "Check for updates", "Set up again (handler of nzblnk links)", "Uninstall"}
	set picked to choose from list choices with title "nzblnk-turbo" with prompt v & return & "What do you want to do?" default items {item 1 of choices} OK button name "Open" cancel button name "Close"
	if picked is false then return
	set c to item 1 of picked
	if c is item 1 of choices then
		runInTerminal("--index") -- (it runs as long as its window; started again, it only opens the page)
	else if c is item 2 of choices then
		do shell script quoted form of exe & " --open-config"
	else if c is item 3 of choices then
		do shell script quoted form of exe & " --open-logs"
	else if c is item 4 of choices then
		runInTerminal("--update")
	else if c is item 5 of choices then
		runInTerminal("--install")
	else
		runInTerminal("--uninstall")
	end if
end run

on runInTerminal(args)
	set exe to POSIX path of (path to resource "nzblnk-turbo")
	tell application "Terminal"
		activate
		do script "exec " & quoted form of exe & " " & args
	end tell
end runInTerminal
