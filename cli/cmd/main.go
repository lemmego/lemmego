package main

import (
	_ "github.com/joho/godotenv/autoload"
	"lemmego.org/cli"
	"log"
)

func main() {
	if err := cli.Execute(); err != nil {
		log.Fatal(err)
	}
}
