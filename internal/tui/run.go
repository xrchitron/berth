package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Options configures how Run executes the TUI.
type Options struct {
	Interval time.Duration
	Once     bool
	NoColor  bool
	Width    int
	Height   int
	Stdin    *os.File
	Stdout   io.Writer
	OutFD    int
}

// Run launches either a single-frame snapshot (--once or non-TTY) or the live raw-mode TUI.
func Run(ctx context.Context, backend Backend, opts Options) error {
	if backend == nil {
		return errors.New("tui backend is required")
	}
	if opts.Interval <= 0 {
		opts.Interval = 2 * time.Second
	}
	if opts.Interval < 200*time.Millisecond {
		opts.Interval = 200 * time.Millisecond
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	outFD := opts.OutFD
	if outFD == 0 {
		if f, ok := opts.Stdout.(*os.File); ok {
			outFD = int(f.Fd())
		} else {
			outFD = -1
		}
	}

	noColor := opts.NoColor || os.Getenv("NO_COLOR") != ""
	w, h := opts.Width, opts.Height
	if w <= 0 || h <= 0 {
		if tw, th, ok := terminalSize(outFD); ok {
			if w <= 0 {
				w = tw
			}
			if h <= 0 {
				h = th
			}
		} else {
			if w <= 0 {
				w = 80
			}
			if h <= 0 {
				h = 24
			}
		}
	}

	model := NewModel(w, h, noColor)
	model.SetSnapshot(backend.Fetch(ctx))

	stdinFD := int(opts.Stdin.Fd())
	if opts.Once || !isTerminal(stdinFD) || !isTerminal(outFD) {
		_, err := io.WriteString(opts.Stdout, model.RenderOnce())
		return err
	}

	return runInteractive(ctx, backend, model, opts, stdinFD, outFD)
}

func runInteractive(ctx context.Context, backend Backend, model *Model, opts Options, stdinFD, outFD int) (retErr error) {
	origState, err := makeRaw(stdinFD)
	if err != nil {
		// Fall back gracefully to one-shot render if raw mode is unavailable.
		_, wErr := io.WriteString(opts.Stdout, model.RenderOnce())
		return wErr
	}

	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		_, _ = io.WriteString(opts.Stdout, "\x1b[0m\x1b[?25h\x1b[?1049l")
		_ = restoreTerm(stdinFD, origState)
	}
	defer func() {
		if r := recover(); r != nil {
			restore()
			panic(r)
		}
		restore()
	}()

	// Enter alternate screen and hide cursor.
	if _, err := io.WriteString(opts.Stdout, "\x1b[?1049h\x1b[?25l"); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)

	keyCh := make(chan Key, 16)
	go readKeys(runCtx, opts.Stdin, keyCh)

	draw := func() {
		frame := formatAltScreenFrame(model.RenderFrame())
		_, _ = opts.Stdout.Write(frame)
	}

	draw()

	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-runCtx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-winchCh:
			if tw, th, ok := terminalSize(outFD); ok {
				model.Resize(tw, th)
				draw()
			}
		case <-ticker.C:
			model.SetSnapshot(backend.Fetch(runCtx))
			draw()
		case k, ok := <-keyCh:
			if !ok {
				return nil
			}
			cmd := model.HandleKey(k)
			if cmd.Quit {
				return nil
			}
			if cmd.Action != nil {
				executeAction(runCtx, backend, model, cmd.Action)
				model.SetSnapshot(backend.Fetch(runCtx))
			} else if cmd.Refresh {
				model.SetSnapshot(backend.Fetch(runCtx))
			}
			draw()
		}
	}
}

func executeAction(_ context.Context, backend Backend, model *Model, act *ConfirmPrompt) {
	var (
		msg string
		err error
	)
	switch act.Kind {
	case ActionReleaseLease:
		msg, err = backend.ReleaseLease(act.Target, act.Shadow)
	case ActionBumpWaiter:
		msg, err = backend.BumpWaiter(act.WaiterID)
	case ActionForceWaiter:
		msg, err = backend.ForceWaiter(act.WaiterID)
	case ActionResetSamples:
		msg, err = backend.ResetSamples()
	case ActionSetupInstall:
		msg, err = backend.RunSetup(false)
	case ActionSetupRemove:
		msg, err = backend.RunSetup(true)
	default:
		return
	}
	if err != nil {
		model.SetFlash(fmt.Sprintf("Error: %v", err), true)
		return
	}
	if msg == "" {
		msg = "Done"
	}
	model.SetFlash(msg, false)
}

func formatAltScreenFrame(rendered string) []byte {
	var buf bytes.Buffer
	buf.Grow(len(rendered) + 128)
	// Synchronized output begin + home cursor.
	buf.WriteString("\x1b[?2026h\x1b[H")
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	for i, line := range lines {
		buf.WriteString(line)
		buf.WriteString("\x1b[K")
		if i < len(lines)-1 {
			buf.WriteString("\r\n")
		}
	}
	// Clear any leftover rows below and end synchronized output.
	buf.WriteString("\x1b[J\x1b[?2026l")
	return buf.Bytes()
}

func readKeys(ctx context.Context, r io.Reader, out chan<- Key) {
	defer close(out)
	var buf [32]byte
	fastEOFs := 0
	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		n, err := r.Read(buf[:])
		if n > 0 {
			fastEOFs = 0
			data := buf[:n]
			for len(data) > 0 {
				k, consumed := ParseKey(data)
				if consumed <= 0 {
					break
				}
				data = data[consumed:]
				if k.Kind == KeyNone {
					continue
				}
				select {
				case out <- k:
				case <-ctx.Done():
					return
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if ctx.Err() != nil {
					return
				}
				// VMIN=0, VTIME=1 returns (0, io.EOF) after ~100ms with no input;
				// repeated immediate EOFs indicate a genuinely closed PTY/stream.
				if time.Since(start) < 15*time.Millisecond {
					fastEOFs++
					if fastEOFs >= 5 {
						return
					}
				} else {
					fastEOFs = 0
				}
				continue
			}
			return
		}
	}
}
