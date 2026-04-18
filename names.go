package main

import (
	"fmt"
	"math/rand"
)

var adjectives = []string{
	"swift", "calm", "neat", "bold", "keen",
	"warm", "cool", "fair", "wise", "bright",
	"quick", "still", "fresh", "clear", "sharp",
}

var animals = []string{
	"falcon", "otter", "heron", "fox", "owl",
	"wolf", "lynx", "hawk", "bear", "crane",
	"wren", "pike", "elk", "jay", "finch",
}

func generateName() string {
	a := adjectives[rand.Intn(len(adjectives))]
	b := animals[rand.Intn(len(animals))]
	return fmt.Sprintf("%s-%s", a, b)
}
