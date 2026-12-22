package main

import (
	"os/exec"
	"runtime"
)

// openBrowser opens url in the default web browser.
func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

// ytdlpInstallHint is the command that installs yt-dlp on this system.
func ytdlpInstallHint() string {
	if runtime.GOOS == "windows" {
		return "winget install yt-dlp.yt-dlp"
	}
	return "mkdir -p ~/.local/bin && curl -L https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_linux -o ~/.local/bin/yt-dlp && chmod +x ~/.local/bin/yt-dlp"
}
