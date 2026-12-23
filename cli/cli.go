package cli

import (
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ScanStr scans the given input
func ScanStr(input *string, label string) {
	fmt.Print(fmt.Sprintf("Enter the %s name: ", label))
	_, err := fmt.Scanln(input)
	if err != nil {
		log.Fatal(fmt.Sprintf("Error reading %s name:", label), err)
	}
}

// CopyFile is a helper function to copy a file
func CopyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destinationFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destinationFile.Close()

	_, err = io.Copy(destinationFile, sourceFile)
	if err != nil {
		return err
	}
	//err = os.Chmod(dst, 0644) // Set the file permissions
	//if err != nil {
	//	return err
	//}
	//
	// Copy file info (like modification times)
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// CopyDir copies the src dir to dst
func CopyDir(src string, dst string) error {
	entries, err := ioutil.ReadDir(src)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}

	for _, entry := range entries {
		sourcePath := filepath.Join(src, entry.Name())
		destPath := filepath.Join(dst, entry.Name())

		if entry.IsDir() {
			err = CopyDir(sourcePath, destPath)
			if err != nil {
				return err
			}
		} else {
			// Check if the destination file exists
			if _, err := os.Stat(destPath); err == nil {
				// If the file exists, remove it before copying
				if err := os.Remove(destPath); err != nil {
					return fmt.Errorf("failed to remove existing destination file: %v", err)
				}
			}
			err = CopyFile(sourcePath, destPath)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// RemoveDirs removes the list of given directories
func RemoveDirs(dirPath string, dirNames []string) {
	fmt.Println("> Cleaning up...")
	for _, dirName := range dirNames {
		if err := os.RemoveAll(filepath.Join(dirPath, dirName)); err != nil {
			fmt.Println("Warning: Unable to remove .git directory:", err)
		}
	}
}

// EnsureBinary ensures the git binary is present in the system
func EnsureBinary(binary string) {
	// Check if the given binary is installed
	if _, err := lookPath(binary); err != nil {
		log.Fatal(fmt.Sprintf("Error: %s must be installed to use this command.", binary))
	}
}

var lookPath = exec.LookPath

// HasBinary returns if the given binary is installed in the system
func HasBinary(binary string) bool {
	if _, err := exec.LookPath(binary); err != nil {
		return false
	}
	return true
}

// DirPath returns the full directory path for a directory name
func DirPath(dirname string) string {
	currentDir, _ := os.Getwd()
	return filepath.Join(currentDir, dirname)
}

// EnsureEmptyDir ensures the directory in which the project should be created is empty
func EnsureEmptyDir(dirname string) {
	if err := ensureEmptyDir(dirname); err != nil {
		log.Fatal(err)
	}
}

func ensureEmptyDir(dirname string) error {
	dirPath, err := validateDestination(dirname)
	if err != nil {
		return err
	}
	created, err := validateDestinationContents(dirPath)
	if err != nil {
		return err
	}
	if created {
		fmt.Printf("> Creating new directory: %s\n", dirname)
	}
	return nil
}

func validateDestinationContents(dirPath string) (bool, error) {
	if _, err := os.Lstat(dirPath); os.IsNotExist(err) {
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			return false, fmt.Errorf("creating destination: %w", err)
		}
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("checking destination: %w", err)
	}

	info, err := os.Stat(dirPath)
	if err != nil {
		return false, fmt.Errorf("checking destination: %w", err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("the destination must be a directory")
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return false, fmt.Errorf("reading destination: %w", err)
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("the directory must be empty to create a new project")
	}
	return false, nil
}

func validateDestination(dirname string) (string, error) {
	if strings.TrimSpace(dirname) == "" {
		return "", fmt.Errorf("destination must not be empty")
	}
	if filepath.IsAbs(dirname) || filepath.VolumeName(dirname) != "" {
		return "", fmt.Errorf("destination must be a relative path")
	}

	clean := filepath.Clean(dirname)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("destination must remain within the current directory")
	}

	dirPath := DirPath(clean)
	current := DirPath("")
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("destination must not contain symbolic links")
			}
			continue
		}
		if os.IsNotExist(err) {
			break
		}
		return "", fmt.Errorf("checking destination: %w", err)
	}
	return dirPath, nil
}

// HasDirectory returns true if a directory exists and false otherwise
func HasDirectory(dirPath string) bool {
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		return false
	}
	return true
}

// CreateDirIfNotExists creates a directory if it does not exist
func CreateDirIfNotExists(dirPath string) {
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		err := os.MkdirAll(dirPath, 0755)
		if err != nil {
			log.Fatal("Error creating directory:", err)
		}
	}
}

// RunCommand runs a command in a specific directory
func RunCommand(dirPath string, command string, args ...string) {
	output, err := runCommand(dirPath, command, args...)
	if len(output) > 0 {
		fmt.Printf("%s\n", output)
	}
	if err != nil {
		log.Fatalf("command %s %v failed: %v\n%s", command, args, err, output)
	}
}

var runCommand = func(dirPath string, command string, args ...string) ([]byte, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dirPath
	return cmd.CombinedOutput()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
