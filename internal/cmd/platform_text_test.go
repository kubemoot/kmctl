package cmd

import "runtime"

// missingFileText is what the operating system says about a file that is not there.
func missingFileText() string {
	if runtime.GOOS == "windows" {
		return "cannot find the file specified"
	}
	return "no such file"
}

// refusedText is what the operating system says about a connection to a port nobody listens on.
func refusedText() string {
	if runtime.GOOS == "windows" {
		return "actively refused"
	}
	return "connection refused"
}
