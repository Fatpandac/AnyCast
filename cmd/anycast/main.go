package main

import (
	"flag"
	"fmt"
	"log"

	"github.com/Fatpandac/AnyCast/internal/server"
)

var version = "dev"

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
	if err := server.Run(); err != nil {
		log.Fatal(err)
	}
}
