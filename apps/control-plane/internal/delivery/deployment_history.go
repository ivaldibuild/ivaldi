package delivery

// PreviousRelease reads a Target's history, the Releases of the
// Application's Deployments that reached healthy there, oldest first, and
// returns the Release a rollback to the previous Release goes to: the one
// the current Release replaced when it was rolled out.
//
// The history is read as a stack. Deploying the current Release again
// changes nothing; deploying a Release already on the stack backs out of
// everything above it; any other Release goes on top. When the current
// Release was reached by backing out, there is no previous Release: the
// Release below it ran before, and the ones it backed out of are not a
// rollback but a move forward again.
func PreviousRelease(history []string) (string, bool) {
	var stack []string
	backedOut := false
	for _, releaseID := range history {
		if n := len(stack); n > 0 && stack[n-1] == releaseID {
			continue
		}
		if i := indexOf(stack, releaseID); i >= 0 {
			stack, backedOut = stack[:i+1], true
			continue
		}
		stack, backedOut = append(stack, releaseID), false
	}
	if backedOut || len(stack) < 2 {
		return "", false
	}
	return stack[len(stack)-2], true
}

func indexOf(ids []string, id string) int {
	for i, v := range ids {
		if v == id {
			return i
		}
	}
	return -1
}
