package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"time"
)

// hog uses up one limit until it is stopped (A6). It says what it is doing, so
// the log of the step that was stopped is worth reading.
func hog(what string) {
	switch what {
	case "time":
		for i := 0; ; i++ {
			fmt.Printf("ACCEPT-HOG time %d s\n", i)
			time.Sleep(time.Second)
		}
	case "memory":
		held := [][]byte{}
		for i := 0; ; i++ {
			block := make([]byte, 32<<20)
			for at := range block {
				block[at] = byte(at)
			}
			held = append(held, block)
			fmt.Printf("ACCEPT-HOG memory %d MiB\n", 32*len(held))
			time.Sleep(20 * time.Millisecond)
		}
	case "disk":
		file, err := os.Create("hog.bin")
		if err != nil {
			log.Fatal(err)
		}
		block := make([]byte, 8<<20)
		for at := range block {
			block[at] = byte(at * 7)
		}
		for i := 1; ; i++ {
			if _, err := file.Write(block); err != nil {
				log.Fatalf("ACCEPT-HOG disk: %v", err)
			}
			if err := file.Sync(); err != nil {
				log.Fatalf("ACCEPT-HOG disk: %v", err)
			}
			fmt.Printf("ACCEPT-HOG disk %d MiB\n", 8*i)
			time.Sleep(20 * time.Millisecond)
		}
	case "pids":
		for i := 1; ; i++ {
			if err := exec.Command(os.Args[0], "hog", "time").Start(); err != nil {
				log.Fatalf("ACCEPT-HOG pids: %d started, then %v", i, err)
			}
		}
	default:
		log.Fatalf("unknown limit %q", what)
	}
}
