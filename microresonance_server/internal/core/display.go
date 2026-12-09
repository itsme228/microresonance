package core

import (
	"flag"
	"log"
	"os"
	"runtime"
)

// autoSelectGUI переключает в TUI, если -gpu не задан явно и графики нет.
func autoSelectGUI() {
	explicit := false
	flag.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "gpu" })
	if explicit || runtime.GOOS != "linux" {
		return
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		log.Print("no display found, starting terminal UI")
		*gpu = false
	}
}
