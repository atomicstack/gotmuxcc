package gotmuxcc

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type query struct {
	tmux      *Tmux
	command   []string
	flagArgs  []string
	posArgs   []string
	variables []string
}

func newQuery(t *Tmux) *query {
	return &query{
		tmux:     t,
		command:  make([]string, 0),
		flagArgs: make([]string, 0),
		posArgs:  make([]string, 0),
	}
}

func (q *query) cmd(parts ...string) *query {
	q.command = append(q.command, parts...)
	return q
}

func (q *query) fargs(args ...string) *query {
	q.flagArgs = append(q.flagArgs, args...)
	return q
}

func (q *query) pargs(args ...string) *query {
	q.posArgs = append(q.posArgs, args...)
	return q
}

func (q *query) vars(v ...string) *query {
	q.variables = append(q.variables[:0], v...)
	return q
}

// format returns the tmux format that carries the requested variables. Each
// value is written through tmux's q: modifier (format.c, format_quote_shell),
// which puts a backslash before "|" and "\\" among others, and is followed by
// an unescaped "|". A value may therefore contain anything at all without
// shifting the fields after it. That matters because several of these values
// are not ours: a pane title is set by whatever program runs in the pane, a
// path by whoever named the directory.
//
// Each variable appears exactly once. tmux looks some of them up from the OS
// every time they are mentioned (pane_current_command, pane_current_path), so
// an encoding that mentions a variable twice, such as a length prefix
// "#{n:var}:#{var}", can see two different values in one record.
func (q *query) format() string {
	var b strings.Builder
	for _, variable := range q.variables {
		fmt.Fprintf(&b, "#{q:%s}|", variable)
	}
	return b.String()
}

// formatFlag is the flag the command takes its format with.
func (q *query) formatFlag() string {
	if q.command[0] == "display-message" {
		return "-p"
	}
	return "-F"
}

func (q *query) build() (string, error) {
	if q.tmux == nil {
		return "", errors.New("gotmuxcc: query has no tmux instance")
	}
	if len(q.command) == 0 {
		return "", errors.New("gotmuxcc: query has no command")
	}

	parts := make([]string, 0, len(q.command)+len(q.flagArgs)+len(q.posArgs)+4)
	parts = append(parts, q.command...)
	for _, fa := range q.flagArgs {
		parts = append(parts, quoteArgument(fa))
	}

	if len(q.variables) > 0 {
		parts = append(parts, q.formatFlag(), quoteArgument(q.format()))
	}

	for _, pa := range q.posArgs {
		parts = append(parts, quoteArgument(pa))
	}

	return strings.Join(parts, " "), nil
}

func (q *query) run() (*queryOutput, error) {
	return q.runContext(context.Background())
}

func (q *query) runContext(ctx context.Context) (*queryOutput, error) {
	command, err := q.build()
	if err != nil {
		return nil, err
	}

	result, err := q.tmux.runCommandContext(ctx, command)
	if err != nil {
		return nil, err
	}

	return &queryOutput{
		result:    result,
		variables: append([]string(nil), q.variables...),
	}, nil
}

type queryOutput struct {
	result    commandResult
	variables []string
}

// collect decodes one record per output line. A line the decoder cannot
// account for is an error rather than a best guess: mapping it onto the wrong
// fields is exactly what the encoding exists to prevent, and only a tmux bug
// or a desynchronised connection can produce one.
// errRecordIncomplete reports that the line ends before the record does. tmux writes the expanded format verbatim, so a value that contains a
// newline splits its record over more than one output line.
var errRecordIncomplete = errors.New("gotmuxcc: record continues on the next line")

// collect decodes one record per output line, joining lines when a value
// contained a newline. A line the decoder cannot account for is an error
// rather than a best guess: mapping it onto the wrong fields is exactly what
// the encoding exists to prevent, and only a tmux bug or a desynchronised
// connection can produce one.
func (o *queryOutput) collect() ([]queryResult, error) {
	results := make([]queryResult, 0)
	if len(o.variables) == 0 {
		return results, nil
	}

	pending := ""
	for _, line := range o.result.Lines {
		if pending != "" {
			line = pending + "\n" + line
		} else if line == "" {
			continue
		}
		entry, err := decodeRecord(line, o.variables)
		if errors.Is(err, errRecordIncomplete) {
			pending = line
			continue
		}
		if err != nil {
			return nil, err
		}
		pending = ""
		results = append(results, entry)
	}
	if pending != "" {
		return nil, fmt.Errorf("gotmuxcc: malformed record: output ended inside %q", pending)
	}

	return results, nil
}

// decodeRecord parses one record in the encoding format produces: a backslash
// makes the next byte literal, whatever it is, and an unescaped "|" ends a
// field. Not depending on which bytes tmux chooses to escape keeps this
// correct across tmux versions, which differ on newline and tab.
func decodeRecord(line string, variables []string) (queryResult, error) {
	entry := make(queryResult, len(variables))
	var field strings.Builder
	next := 0
	for i := 0; i < len(line); i++ {
		if next == len(variables) {
			return nil, fmt.Errorf("gotmuxcc: malformed record: %d trailing bytes after %s in %q", len(line)-i, variables[len(variables)-1], line)
		}
		switch c := line[i]; c {
		case '\\':
			i++
			if i == len(line) {
				// An escaped newline: the value continues on the next line.
				return nil, fmt.Errorf("%w: %s ends in an escape in %q", errRecordIncomplete, variables[next], line)
			}
			field.WriteByte(line[i])
		case '|':
			entry[variables[next]] = field.String()
			field.Reset()
			next++
		default:
			field.WriteByte(c)
		}
	}
	if next < len(variables) {
		return nil, fmt.Errorf("%w: %s is not terminated in %q", errRecordIncomplete, variables[next], line)
	}
	return entry, nil
}

// listAs runs q and converts every record in its output with conv. It is the
// shared body of the List* methods, which would otherwise each repeat the same
// run/decode/convert sequence once per entity type.
func listAs[T any](ctx context.Context, q *query, conv func(queryResult, *Tmux) *T) ([]*T, error) {
	output, err := q.runContext(ctx)
	if err != nil {
		return nil, err
	}
	results, err := output.collect()
	if err != nil {
		return nil, err
	}
	items := make([]*T, 0, len(results))
	for _, result := range results {
		items = append(items, conv(result, q.tmux))
	}
	return items, nil
}

// one returns the first record, or an empty one when the command printed
// nothing.
func (o *queryOutput) one() (queryResult, error) {
	collected, err := o.collect()
	if err != nil {
		return nil, err
	}
	if len(collected) == 0 {
		return queryResult{}, nil
	}
	return collected[0], nil
}

func (o *queryOutput) raw() string {
	return strings.Join(o.result.Lines, "\n")
}

type queryResult map[string]string

func (q queryResult) get(key string) string {
	return q[key]
}

// argv returns the command as plain arguments for a one-shot tmux client,
// without the quoting that control mode's line parser needs.
func (q *query) argv() []string {
	parts := make([]string, 0, len(q.command)+len(q.flagArgs)+len(q.posArgs)+2)
	parts = append(parts, q.command...)
	parts = append(parts, q.flagArgs...)
	if len(q.variables) > 0 {
		parts = append(parts, q.formatFlag(), q.format())
	}
	parts = append(parts, q.posArgs...)
	return parts
}

// runExec runs the query as a plain tmux client instead of over control mode.
// It exists for commands that must work with no server to attach to.
func (q *query) runExec() (*queryOutput, error) {
	if q.tmux == nil {
		return nil, errors.New("gotmuxcc: query has no tmux instance")
	}
	if len(q.command) == 0 {
		return nil, errors.New("gotmuxcc: query has no command")
	}
	args := q.argv()
	out, err := tmuxExecCommand(q.tmux.dial.tmuxBinary, q.tmux.dial.env, q.tmux.socketPath, args)
	if err != nil {
		return nil, err
	}
	// Keep every line, blank ones included: a record whose value holds
	// consecutive newlines needs them to decode. Only the newline tmux
	// appends after the last record is removed.
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	return &queryOutput{
		result:    commandResult{Command: strings.Join(args, " "), Lines: lines},
		variables: append([]string(nil), q.variables...),
	}, nil
}
