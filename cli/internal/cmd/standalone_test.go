package cmd

import "testing"

func TestBuildCLIHasNoPlatformCommands(t *testing.T) {
	for _, name := range []string{"build", "test", "workspace", "credential"} {
		cmd, _, err := rootCmd.Find([]string{name})
		found := err == nil && cmd != rootCmd
		if found != (name == "build" || name == "test") {
			t.Errorf("command %s registered = %t", name, found)
		}
	}
}
