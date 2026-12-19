package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"syscall"

	"github.com/Fatpandac/AnyCast/internal/server"
)

var version, commit = "dev", ""

func main() {
	showVersion := flag.Bool("version", false, "显示构建版本")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() != 0 {
		log.Fatal("请在 config.yaml 所在目录直接运行 anycast")
	}
	server.Version, server.Commit = version, commit
	err := server.Run()
	if errors.Is(err, server.ErrRestart) {
		// Same PID, so systemd or launchd keep supervising the new binary.
		var exe string
		if exe, err = os.Executable(); err == nil {
			err = syscall.Exec(exe, os.Args, os.Environ())
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}
