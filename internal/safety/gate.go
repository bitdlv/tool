package safety

import "fmt"

// RequireYes blocks every mutating database operation unless the caller opts in.
func RequireYes(yes bool, action string) error {
	if yes {
		return nil
	}
	return fmt.Errorf("dry-run only: %s was not executed; rerun with --yes after reviewing the plan", action)
}
