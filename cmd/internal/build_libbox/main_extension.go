// karing
package main

import (
	"os"
	"path/filepath"
	"strings"

	_ "github.com/sagernet/gomobile"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
)

func getGoMobilePath() string {
	if C.IsWindows {
		return "/gomobile.exe"
	}
	return "/gomobile"
}

func commandEnv() []string {
	env := os.Environ()
	if !C.IsWindows {
		return env
	}

	filtered := env[:0]
	for _, entry := range env {
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func cleanGoMobileGenerated() {
	matches, err := filepath.Glob(filepath.Join("build", "*", "libbox"))
	if err != nil {
		log.Fatal(err)
	}
	for _, match := range matches {
		if err = os.RemoveAll(match); err != nil {
			log.Fatal(err)
		}
	}
}
