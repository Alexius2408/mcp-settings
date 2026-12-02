package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Programs that buttons run often call Android tools (termux-notification,
// am, rish). Those need Android's variables (BOOTCLASSPATH, ANDROID_* …);
// without them they fail quietly, e.g. no notification appears. The app
// passes them on from its own environment, or copies them from another
// Termux process when a service started without them.

var (
	androidEnvOnce sync.Once
	androidEnvVars []string
)

func isAndroidVar(kv string) bool {
	for _, p := range []string{"BOOTCLASSPATH=", "DEX2OATBOOTCLASSPATH=", "SYSTEMSERVERCLASSPATH=", "ANDROID_", "EXTERNAL_STORAGE="} {
		if strings.HasPrefix(kv, p) {
			return true
		}
	}
	return false
}

func androidEnv() []string {
	androidEnvOnce.Do(func() {
		for _, kv := range os.Environ() {
			if isAndroidVar(kv) {
				androidEnvVars = append(androidEnvVars, kv)
			}
		}
		if len(androidEnvVars) > 0 {
			return
		}
		files, _ := filepath.Glob("/proc/[0-9]*/environ")
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil || !bytes.Contains(data, []byte("BOOTCLASSPATH=")) {
				continue
			}
			for _, kv := range strings.Split(string(data), "\x00") {
				if isAndroidVar(kv) {
					androidEnvVars = append(androidEnvVars, kv)
				}
			}
			return
		}
	})
	return androidEnvVars
}
