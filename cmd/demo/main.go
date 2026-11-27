package main

import (
	"log"
	"time"
)

func main() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for t := range ticker.C {
		log.Println("Tick: ", t)
	}
}
