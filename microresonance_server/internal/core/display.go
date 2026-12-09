package core

import (
	"log"
	"net"
	"os"
	"os/exec"
)

// serveWeb печатает адрес интерфейса, при наличии графики открывает браузер и ждёт.
func serveWeb() {
	_, port, err := net.SplitHostPort(*httpAddr)
	if err != nil {
		log.Fatalf("-ui=web needs -http: %v", err)
	}
	url := "http://localhost:" + port + "/"
	log.Printf("[web] interface: %s", url)
	if *openBrowser && (os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "") {
		if err := exec.Command("xdg-open", url).Start(); err != nil {
			log.Printf("[web] open browser: %v", err)
		}
	}
	select {}
}
