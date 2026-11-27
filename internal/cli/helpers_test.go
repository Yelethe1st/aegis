package cli

import "io"

// run executes the command tree as main does, for the unit tests.
func run(args []string, out io.Writer) error {
	cmd := NewRootCommand()
	cmd.SetArgs(args)
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	return cmd.Execute()
}

func runStatus(args []string, out io.Writer) error {
	return run(append([]string{"status"}, args...), out)
}
