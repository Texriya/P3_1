package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

func main() {
	mode := flag.String("mode", "prepare", "prepare, generate, load, or verify")
	duration := flag.Duration("duration", 30*time.Second, "load duration")
	rps := flag.Int("rps", 200, "target requests per second")
	profile := flag.Bool("profile", false, "capture CPU profiles during the load window")
	flag.Parse()
	c := config()
	var err error
	switch *mode {
	case "generate":
		err = generateArtifacts(c.stateDir)
	case "prepare":
		err = prepare(c)
	case "load":
		err = runLoad(c, *duration, *rps, *profile)
	case "verify":
		err = verify(c)
	default:
		err = fmt.Errorf("unknown mode %q", *mode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
