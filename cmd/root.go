package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	zone "github.com/lrstanley/bubblezone"
	"github.com/opencode-ai/opencode/internal/app"
	"github.com/opencode-ai/opencode/internal/channel"
	"github.com/opencode-ai/opencode/internal/config"
	"github.com/opencode-ai/opencode/internal/cron"
	"github.com/opencode-ai/opencode/internal/db"
	"github.com/opencode-ai/opencode/internal/format"
	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/opencode-ai/opencode/internal/pubsub"
	"github.com/opencode-ai/opencode/internal/tui"
	"github.com/opencode-ai/opencode/internal/version"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "opencode",
	Short: "Terminal-based AI assistant for software development",
	Long: `OpenCode is a powerful terminal-based AI assistant that helps with software development tasks.
It provides an interactive chat interface with AI capabilities, code analysis, and LSP integration
to assist developers in writing, debugging, and understanding code directly from the terminal.`,
	Example: `
  # Run in interactive mode
  opencode

  # Run with debug logging
  opencode -d

  # Run with debug logging in a specific directory
  opencode -d -c /path/to/project

  # Print version
  opencode -v

  # Run a single non-interactive prompt
  opencode -p "Explain the use of context in Go"

  # Run a single non-interactive prompt with JSON output format
  opencode -p "Explain the use of context in Go" -f json
  `,
	RunE: func(cmd *cobra.Command, args []string) error {
		// If the help flag is set, show the help message
		if cmd.Flag("help").Changed {
			cmd.Help()
			return nil
		}
		if cmd.Flag("version").Changed {
			fmt.Println(version.Version)
			return nil
		}

		// Load the config
		debug, _ := cmd.Flags().GetBool("debug")
		cwd, _ := cmd.Flags().GetString("cwd")
		prompt, _ := cmd.Flags().GetString("prompt")
		outputFormat, _ := cmd.Flags().GetString("output-format")
		quiet, _ := cmd.Flags().GetBool("quiet")

		// Validate format option
		if !format.IsValid(outputFormat) {
			return fmt.Errorf("invalid format option: %s\n%s", outputFormat, format.GetHelpText())
		}

		if cwd != "" {
			err := os.Chdir(cwd)
			if err != nil {
				return fmt.Errorf("failed to change directory: %v", err)
			}
		}
		if cwd == "" {
			c, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("failed to get current working directory: %v", err)
			}
			cwd = c
		}
		_, err := config.Load(cwd, debug)
		if err != nil {
			return err
		}

		// Connect DB, this will also run migrations
		conn, err := db.Connect()
		if err != nil {
			return err
		}

		// Create main context for the application
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		app, err := app.New(ctx, conn)
		if err != nil {
			logging.Error("Failed to create app: %v", err)
			return err
		}
		// Defer shutdown here so it runs for both interactive and non-interactive modes
		defer app.Shutdown()

		// Non-interactive mode
		if prompt != "" {
			// Run non-interactive flow using the App method
			return app.RunNonInteractive(ctx, prompt, outputFormat, quiet)
		}

		// Interactive mode
		// Set up the TUI
		zone.NewGlobal()
		program := tea.NewProgram(
			tui.New(app),
			tea.WithAltScreen(),
		)

		// Setup the subscriptions, this will send services events to the TUI
		ch, cancelSubs := setupSubscriptions(app, ctx)

		// Create a context for the TUI message handler
		tuiCtx, tuiCancel := context.WithCancel(ctx)
		var tuiWg sync.WaitGroup
		tuiWg.Add(1)

		// Set up message handling for the TUI
		go func() {
			defer tuiWg.Done()
			defer logging.RecoverPanic("TUI-message-handler", func() {
				attemptTUIRecovery(program)
			})

			for {
				select {
				case <-tuiCtx.Done():
					logging.Info("TUI message handler shutting down")
					return
				case msg, ok := <-ch:
					if !ok {
						logging.Info("TUI message channel closed")
						return
					}
					program.Send(msg)
				}
			}
		}()

		// Cleanup function for when the program exits
		cleanup := func() {
			// Shutdown the app
			app.Shutdown()

			// Cancel subscriptions first
			cancelSubs()

			// Then cancel TUI message handler
			tuiCancel()

			// Wait for TUI message handler to finish
			tuiWg.Wait()

			logging.Info("All goroutines cleaned up")
		}

		// Run the TUI
		result, err := program.Run()
		cleanup()

		if err != nil {
			logging.Error("TUI error: %v", err)
			return fmt.Errorf("TUI error: %v", err)
		}

		logging.Info("TUI exited with result: %v", result)
		return nil
	},
}

// attemptTUIRecovery tries to recover the TUI after a panic
func attemptTUIRecovery(program *tea.Program) {
	logging.Info("Attempting to recover TUI after panic")

	// We could try to restart the TUI or gracefully exit
	// For now, we'll just quit the program to avoid further issues
	program.Quit()
}


func setupSubscriber[T any](
	ctx context.Context,
	wg *sync.WaitGroup,
	name string,
	subscriber func(context.Context) <-chan pubsub.Event[T],
	outputCh chan<- tea.Msg,
) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer logging.RecoverPanic(fmt.Sprintf("subscription-%s", name), nil)

		subCh := subscriber(ctx)

		for {
			select {
			case event, ok := <-subCh:
				if !ok {
					logging.Info("subscription channel closed", "name", name)
					return
				}

				var msg tea.Msg = event

				select {
				case outputCh <- msg:
				case <-time.After(2 * time.Second):
					logging.Warn("message dropped due to slow consumer", "name", name)
				case <-ctx.Done():
					logging.Info("subscription cancelled", "name", name)
					return
				}
			case <-ctx.Done():
				logging.Info("subscription cancelled", "name", name)
				return
			}
		}
	}()
}

func setupCronHandler(ctx context.Context, wg *sync.WaitGroup, a *app.App) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer logging.RecoverPanic("cron-handler", nil)

		subCh := a.Scheduler.Subscribe(ctx)
		for {
			select {
			case <-ctx.Done():
				logging.Info("Cron handler shutting down")
				return
			case event, ok := <-subCh:
				if !ok {
					logging.Info("Cron subscription channel closed")
					return
				}
				cronEvent := event.Payload
				handleCronEvent(ctx, a, cronEvent)
			}
		}
	}()
}

func handleCronEvent(ctx context.Context, a *app.App, event cron.CronEvent) {
	logging.Info("Cron event received", "job_id", event.JobID, "prompt_len", len(event.Prompt))

	// Find the most recent session, or create one
	sessions, err := a.Sessions.List(ctx)
	if err != nil {
		logging.Error("Cron: failed to list sessions", "error", err)
		return
	}

	var sessionID string
	if len(sessions) > 0 {
		sessionID = sessions[0].ID
	} else {
		sess, err := a.Sessions.Create(ctx, "Cron: "+event.JobID)
		if err != nil {
			logging.Error("Cron: failed to create session", "error", err)
			return
		}
		sessionID = sess.ID
	}

	// If the agent is busy on this session, log and skip
	if a.CoderAgent.IsSessionBusy(sessionID) {
		logging.Warn("Cron: agent busy, skipping job", "job_id", event.JobID, "session_id", sessionID)
		return
	}

	prompt := fmt.Sprintf("[cron:%s] %s", event.JobID, event.Prompt)
	_, err = a.CoderAgent.Run(ctx, sessionID, prompt)
	if err != nil {
		logging.Error("Cron: failed to run prompt", "job_id", event.JobID, "error", err)
	}
}

func setupChannelHandler(ctx context.Context, wg *sync.WaitGroup, a *app.App) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer logging.RecoverPanic("channel-handler", nil)

		subCh := a.Channel.Subscribe(ctx)
		for {
			select {
			case <-ctx.Done():
				logging.Info("Channel handler shutting down")
				return
			case event, ok := <-subCh:
				if !ok {
					logging.Info("Channel subscription closed")
					return
				}
				msg := event.Payload
				handleChannelMessage(ctx, a, msg)
			}
		}
	}()
}

// channelSessions maps chat_id to session ID for channel-originated conversations.
var (
	channelSessions   = make(map[string]string)
	channelSessionsMu sync.Mutex
)

func handleChannelMessage(ctx context.Context, a *app.App, msg channel.ChannelMessage) {
	chatID := msg.ChatID
	if chatID == "" {
		logging.Warn("Channel message has no chat_id, ignoring")
		return
	}

	logging.Info("Handling channel message",
		"source", msg.Source,
		"chat_id", chatID,
		"user", msg.User,
		"content_len", len(msg.Content),
	)

	channelSessionsMu.Lock()
	sessionID, exists := channelSessions[chatID]
	channelSessionsMu.Unlock()

	if exists {
		// Verify the session still exists in the database
		_, err := a.Sessions.Get(ctx, sessionID)
		if err != nil {
			logging.Warn("Channel session not found in DB, will recreate", "session_id", sessionID, "chat_id", chatID)
			exists = false
		}
	}

	if !exists {
		title := fmt.Sprintf("channel:%s", chatID)
		sess, err := a.Sessions.Create(ctx, title)
		if err != nil {
			logging.Error("Channel: failed to create session", "chat_id", chatID, "error", err)
			return
		}
		sessionID = sess.ID
		a.Permissions.AutoApproveSession(sessionID)

		channelSessionsMu.Lock()
		channelSessions[chatID] = sessionID
		channelSessionsMu.Unlock()

		logging.Info("Channel: created session", "session_id", sessionID, "chat_id", chatID)
	}

	if a.CoderAgent.IsSessionBusy(sessionID) {
		logging.Warn("Channel: agent busy, skipping message", "chat_id", chatID, "session_id", sessionID)
		return
	}

	// Build the prompt with channel context so the agent knows to reply via MCP
	prompt := buildChannelPrompt(msg)

	_, err := a.CoderAgent.Run(ctx, sessionID, prompt)
	if err != nil {
		logging.Error("Channel: failed to run agent", "chat_id", chatID, "error", err)
	}
}

func buildChannelPrompt(msg channel.ChannelMessage) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("<channel source=%q chat_id=%q message_id=%q user=%q ts=%q>\n",
		msg.Source, msg.ChatID, msg.MessageID, msg.User, msg.Timestamp))
	b.WriteString(msg.Content)
	b.WriteString("\n</channel>")

	b.WriteString("\n\n")
	b.WriteString("[CHANNEL CONTEXT] This message arrived from an external channel (")
	b.WriteString(msg.Source)
	b.WriteString("). You MUST reply using the MCP telegram reply tool with chat_id=\"")
	b.WriteString(msg.ChatID)
	b.WriteString("\". Do NOT output a plain text response — use the tool to send your reply back to the channel.")

	if msg.ImagePath != "" {
		b.WriteString(fmt.Sprintf("\n\nThe sender attached an image at path: %s — read it if relevant.", msg.ImagePath))
	}

	return b.String()
}

func setupSubscriptions(a *app.App, parentCtx context.Context) (chan tea.Msg, func()) {
	ch := make(chan tea.Msg, 100)

	wg := sync.WaitGroup{}
	ctx, cancel := context.WithCancel(parentCtx) // Inherit from parent context

	setupSubscriber(ctx, &wg, "logging", logging.Subscribe, ch)
	setupSubscriber(ctx, &wg, "sessions", a.Sessions.Subscribe, ch)
	setupSubscriber(ctx, &wg, "messages", a.Messages.Subscribe, ch)
	setupSubscriber(ctx, &wg, "permissions", a.Permissions.Subscribe, ch)
	setupSubscriber(ctx, &wg, "coderAgent", a.CoderAgent.Subscribe, ch)
	// Channel messages are handled by the channel handler, not the TUI.
	// They trigger the agent loop directly and route responses via MCP.
	setupChannelHandler(ctx, &wg, a)

	// Start cron event handler to inject prompts into the agent
	setupCronHandler(ctx, &wg, a)

	cleanupFunc := func() {
		logging.Info("Cancelling all subscriptions")
		cancel() // Signal all goroutines to stop

		waitCh := make(chan struct{})
		go func() {
			defer logging.RecoverPanic("subscription-cleanup", nil)
			wg.Wait()
			close(waitCh)
		}()

		select {
		case <-waitCh:
			logging.Info("All subscription goroutines completed successfully")
			close(ch) // Only close after all writers are confirmed done
		case <-time.After(5 * time.Second):
			logging.Warn("Timed out waiting for some subscription goroutines to complete")
			close(ch)
		}
	}
	return ch, cleanupFunc
}

func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	rootCmd.Flags().BoolP("help", "h", false, "Help")
	rootCmd.Flags().BoolP("version", "v", false, "Version")
	rootCmd.Flags().BoolP("debug", "d", false, "Debug")
	rootCmd.Flags().StringP("cwd", "c", "", "Current working directory")
	rootCmd.Flags().StringP("prompt", "p", "", "Prompt to run in non-interactive mode")

	// Add format flag with validation logic
	rootCmd.Flags().StringP("output-format", "f", format.Text.String(),
		"Output format for non-interactive mode (text, json)")

	// Add quiet flag to hide spinner in non-interactive mode
	rootCmd.Flags().BoolP("quiet", "q", false, "Hide spinner in non-interactive mode")

	// Register custom validation for the format flag
	rootCmd.RegisterFlagCompletionFunc("output-format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return format.SupportedFormats, cobra.ShellCompDirectiveNoFileComp
	})
}
