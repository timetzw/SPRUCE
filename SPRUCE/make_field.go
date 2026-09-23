package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/consensys/gnark-crypto/field/generator"
)

func main() {
	// Define the field parameters
	packageName := "modp"
	elementName := "Element"
	// field for prime 31
	modulus := "31"
	outputDir := filepath.Join(".", "modp")

	// Ensure output directory exists
	_ = os.MkdirAll(outputDir, 0755)

	// Generate the field arithmetic code
	err := generator.Generate(packageName, elementName, modulus, outputDir,
		generator.WithASM(filepath.Join(outputDir, "asm"), "asm"),
	)
	if err != nil {
		fmt.Printf("failed to generate field: %v\n", err)
		return
	}

	fmt.Println("successfully generated field arithmetic code")
}
