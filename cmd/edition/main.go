// Command edition runs the Edition feed reader server and its maintenance
// subcommands.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/obra/edition/internal/app"
	"github.com/obra/edition/internal/clustering"
	"github.com/obra/edition/internal/config"
	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/importer"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/openai"
	"github.com/obra/edition/internal/service"
)

// cliStdin and stdinIsTerminal are package variables so tests can supply
// input and pretend whether a terminal is attached. cliReadPassword reads a
// password without echo when a terminal is present.
var (
	cliStdin        io.Reader = os.Stdin
	stdinIsTerminal           = func() bool {
		info, err := os.Stdin.Stat()
		return err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	cliReadPassword = term.ReadPassword
)

// main runs the CLI and exits with its status code.
func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

// runCLI dispatches one Edition subcommand and returns its exit code: 0 on
// success, 1 on a runtime error, and 2 on a usage error.
func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "serve":
		return runServe(args[1:], stderr)
	case "import-freshrss":
		return runImportFreshRSS(args[1:], stdout, stderr)
	case "cluster-eval":
		return runClusterEval(args[1:], stdout, stderr)
	case "recluster":
		return runRecluster(args[1:], stdout, stderr)
	case "embed-backfill":
		return runEmbedBackfill(args[1:], stdout, stderr)
	case "reset-password":
		return runResetPassword(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "edition: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

// printUsage writes the top-level command help.
func printUsage(w io.Writer) {
	fmt.Fprint(w, `Edition is a personal feed reader with AI-assisted triage.

Usage:
  edition serve
  edition import-freshrss --db <snapshot.sqlite> [--cluster-days 30] [--batch-size 2000]
  edition cluster-eval --out <dir> [--days 7] [--embed models] [--deciders models]
                       [--llm model] [--max-articles 0]
  edition recluster [--days 30] [--topics-only] [--run-now]
  edition embed-backfill [--batch-size 64] [--limit 0]
  edition reset-password [--username <name>] [--password-stdin]
  edition help

Run "edition <command> --help" for command flags.
`)
}

// runResetPassword replaces one database user's password and invalidates every
// existing session of that user.
func runResetPassword(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	username := fs.String("username", "", "database username (optional when one user exists)")
	passwordStdin := fs.Bool("password-stdin", false, "read the new password from standard input")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition reset-password: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if !*passwordStdin && !stdinIsTerminal() {
		fmt.Fprintln(stderr, "edition reset-password: refusing to read a password from a non-terminal; pass --password-stdin")
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition reset-password: load config: %v\n", err)
		return 1
	}
	ctx := context.Background()
	d, err := openDatabase(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition reset-password: open database: %v\n", err)
		return 1
	}
	defer d.Close()

	var password string
	if !*passwordStdin && stdinIsTerminal() {
		fmt.Fprint(stderr, "New password: ")
		raw, err := cliReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			fmt.Fprintf(stderr, "edition reset-password: read password: %v\n", err)
			return 1
		}
		password = strings.TrimRight(string(raw), "\r\n")
	} else {
		if !*passwordStdin {
			fmt.Fprint(stderr, "New password: ")
		}
		line, err := bufio.NewReader(cliStdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintf(stderr, "edition reset-password: read password: %v\n", err)
			return 1
		}
		password = strings.TrimRight(line, "\r\n")
	}

	user, err := service.NewAuthService(d).ResetPassword(ctx, *username, password)
	switch {
	case errors.Is(err, service.ErrAmbiguousUser):
		fmt.Fprintln(stderr, "edition reset-password: multiple users exist; pass --username <name>")
		return 2
	case errors.Is(err, service.ErrNotFound) && strings.TrimSpace(*username) != "":
		fmt.Fprintf(stderr, "edition reset-password: user %q not found\n", *username)
		return 1
	case errors.Is(err, service.ErrNotFound):
		fmt.Fprintln(stderr, "no database user exists; complete first-run setup in the web UI or set EDITION_PASSWORD")
		return 1
	case errors.Is(err, service.ErrInvalidInput):
		fmt.Fprintln(stderr, "edition reset-password: password must be between 8 and 72 bytes")
		return 2
	case err != nil:
		fmt.Fprintf(stderr, "edition reset-password: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Password updated for %s; existing sessions invalidated.\n", user.Username)
	return 0
}

// parseFlags parses args into fs. It reports the exit code to use and whether
// parsing succeeded; help requests return (0, false).
func parseFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	return 0, true
}

// openDatabase opens the configured database and applies migrations.
func openDatabase(ctx context.Context, cfg config.Config) (*db.DB, error) {
	d, err := db.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, d); err != nil {
		d.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return d, nil
}

// runServe runs the HTTP server until SIGINT or SIGTERM.
func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition serve: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition serve: load config: %v\n", err)
		return 1
	}

	application, err := app.New(context.Background(), cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition serve: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := application.RunServer(ctx); err != nil {
		fmt.Fprintf(stderr, "edition serve: %v\n", err)
		return 1
	}
	return 0
}

// importStats is the machine-readable import summary printed as the first
// stdout line.
type importStats struct {
	Categories      int `json:"categories"`
	Feeds           int `json:"feeds"`
	EntriesRead     int `json:"entries_read"`
	EntriesInserted int `json:"entries_inserted"`
	JobsEnqueued    int `json:"jobs_enqueued"`
}

// runImportFreshRSS imports a FreshRSS SQLite snapshot into Edition's SQLite
// database.
func runImportFreshRSS(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import-freshrss", flag.ContinueOnError)
	dbPath := fs.String("db", "", "path to the FreshRSS SQLite database (required)")
	clusterDays := fs.Int("cluster-days", 30, "days of imported entries to enqueue background jobs for")
	batchSize := fs.Int("batch-size", 2000, "entries copied per batch")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition import-freshrss: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *dbPath == "" {
		fmt.Fprintln(stderr, "edition import-freshrss: --db is required")
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition import-freshrss: load config: %v\n", err)
		return 1
	}

	ctx := context.Background()
	d, err := openDatabase(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition import-freshrss: %v\n", err)
		return 1
	}
	defer d.Close()

	stats, err := importer.ImportFreshRSS(ctx, d, jobs.NewQueue(d), importer.FreshRSSOptions{
		DBPath:      *dbPath,
		ClusterDays: *clusterDays,
		BatchSize:   *batchSize,
	})
	if err != nil {
		fmt.Fprintf(stderr, "edition import-freshrss: %v\n", err)
		return 1
	}

	summary := importStats{
		Categories:      stats.Categories,
		Feeds:           stats.Feeds,
		EntriesRead:     stats.EntriesRead,
		EntriesInserted: stats.EntriesInserted,
		JobsEnqueued:    stats.JobsEnqueued,
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		fmt.Fprintf(stderr, "edition import-freshrss: encode stats: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(encoded))
	fmt.Fprintf(stdout,
		"Imported %d categories, %d feeds, %d entries (%d new), enqueued %d jobs.\n",
		stats.Categories, stats.Feeds, stats.EntriesRead, stats.EntriesInserted, stats.JobsEnqueued)
	return 0
}

// runClusterEval compares clustering models and writes Markdown and HTML
// reports.
func runClusterEval(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition cluster-eval: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("cluster-eval", flag.ContinueOnError)
	days := fs.Int("days", 7, "article window in days")
	embedModels := fs.String("embed", cfg.EmbedModel, "comma-separated embedding models")
	deciderModels := fs.String("deciders", cfg.DeciderModel, "comma-separated decision models")
	outDir := fs.String("out", "", "report output directory (required)")
	maxArticles := fs.Int("max-articles", 0, "maximum articles to evaluate (0 means all)")
	llmModel := fs.String("llm", cfg.LLMModel, "language model used for overview samples")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition cluster-eval: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *outDir == "" {
		fmt.Fprintln(stderr, "edition cluster-eval: --out is required")
		return 2
	}
	if strings.TrimSpace(cfg.OpenAIAPIKey) == "" {
		fmt.Fprintln(stderr, "edition cluster-eval: OPENAI_API_KEY is required")
		return 1
	}

	ctx := context.Background()
	d, err := openDatabase(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition cluster-eval: %v\n", err)
		return 1
	}
	defer d.Close()

	client := openai.NewClient(cfg.OpenAIBaseURL, cfg.OpenAIAPIKey, nil)
	summary, err := clustering.RunClusterEval(ctx, d, client, client, client, clustering.EvalOptions{
		Days:          *days,
		EmbedModels:   splitCSV(*embedModels),
		DeciderModels: splitCSV(*deciderModels),
		LLMModel:      *llmModel,
		OutDir:        *outDir,
		MaxArticles:   *maxArticles,
	})
	if err != nil {
		fmt.Fprintf(stderr, "edition cluster-eval: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Evaluated %d articles across %d runs.\n", summary.ArticleCount, len(summary.Runs))
	for _, run := range summary.Runs {
		fmt.Fprintf(stdout,
			"- embed=%s decider=%s clusters=%d largest=%d embed_calls=%d embed_ms=%d decide_calls=%d decide_ms=%d clustering_ms=%d\n",
			run.EmbedModel, run.DeciderModel, run.ClusterCount, run.LargestCluster,
			run.EmbedCalls, run.EmbeddingMs, run.DecideCalls, run.DecideLatencyMs, run.ClusteringMs)
	}
	agreementKeys := make([]string, 0, len(summary.PairwiseAgreement))
	for key := range summary.PairwiseAgreement {
		agreementKeys = append(agreementKeys, key)
	}
	sort.Strings(agreementKeys)
	for _, key := range agreementKeys {
		fmt.Fprintf(stdout, "- agreement %s: %.2f\n", key, summary.PairwiseAgreement[key])
	}
	fmt.Fprintf(stdout, "report: %s\n", summary.ReportMDPath)
	fmt.Fprintf(stdout, "html report: %s\n", summary.ReportHTMLPath)
	return 0
}

// runRecluster enqueues a full or topic-only reclustering pass over recent
// articles.
func runRecluster(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("recluster", flag.ContinueOnError)
	days := fs.Int("days", 30, "article window in days")
	topicsOnly := fs.Bool("topics-only", false, "only rediscover topics and refresh ranking")
	runNow := fs.Bool("run-now", false, "drain the queue before exiting")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition recluster: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *days <= 0 {
		fmt.Fprintln(stderr, "edition recluster: --days must be positive")
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition recluster: load config: %v\n", err)
		return 1
	}

	ctx := context.Background()
	d, err := openDatabase(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition recluster: %v\n", err)
		return 1
	}
	defer d.Close()

	queue := jobs.NewQueue(d)
	embedCount, clusterCount := 0, 0

	if !*topicsOnly {
		rows, err := d.Query(ctx, `
			SELECT a.id,
			       EXISTS (
			           SELECT 1 FROM article_embeddings e
			           WHERE e.article_id = a.id AND e.model = ?
			       )
			FROM visible_articles a
			WHERE a.published_at >= ?
			ORDER BY a.id`,
			cfg.EmbedModel,
			db.FormatTime(time.Now().UTC().Add(-time.Duration(*days)*24*time.Hour)))
		if err != nil {
			fmt.Fprintf(stderr, "edition recluster: query recent articles: %v\n", err)
			return 1
		}

		type reclusterArticle struct {
			id       int64
			embedded bool
		}
		articles := make([]reclusterArticle, 0)
		for rows.Next() {
			var article reclusterArticle
			if err := rows.Scan(&article.id, &article.embedded); err != nil {
				rows.Close()
				fmt.Fprintf(stderr, "edition recluster: scan recent article: %v\n", err)
				return 1
			}
			articles = append(articles, article)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			fmt.Fprintf(stderr, "edition recluster: iterate recent articles: %v\n", err)
			return 1
		}
		rows.Close()

		// Enqueue only after the read cursor is closed, so a slow insert never
		// holds the article scan open.
		for _, article := range articles {
			payload := map[string]int64{"article_id": article.id}
			kind := jobs.KindEmbed
			if article.embedded {
				kind = jobs.KindStoryCluster
				clusterCount++
			} else {
				embedCount++
			}
			if err := queue.Enqueue(ctx, kind, "", payload); err != nil {
				fmt.Fprintf(stderr, "edition recluster: enqueue %s for article %d: %v\n", kind, article.id, err)
				return 1
			}
			if article.embedded {
				if err := queue.Enqueue(ctx, jobs.KindTopicAssign, "", payload); err != nil {
					fmt.Fprintf(stderr, "edition recluster: enqueue topic_assign for article %d: %v\n", article.id, err)
					return 1
				}
			}
		}
	}

	if err := queue.Enqueue(ctx, jobs.KindTopicDiscover, "", map[string]int{"lookback_days": *days}); err != nil {
		fmt.Fprintf(stderr, "edition recluster: enqueue topic discovery: %v\n", err)
		return 1
	}
	if err := queue.Enqueue(ctx, jobs.KindRankRefresh, "", struct{}{}); err != nil {
		fmt.Fprintf(stderr, "edition recluster: enqueue rank refresh: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Enqueued %d embed jobs, %d story cluster jobs, 1 topic discovery job, and 1 rank refresh.\n",
		embedCount, clusterCount)

	if *runNow {
		application, err := app.New(ctx, cfg, app.WithDB(d))
		if err != nil {
			fmt.Fprintf(stderr, "edition recluster: %v\n", err)
			return 1
		}
		const drainCap = 100000
		ran := 0
		more := true
		for more && ran < drainCap {
			more, err = application.Queue.RunOnce(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "edition recluster: run queue: %v\n", err)
				return 1
			}
			if more {
				ran++
			}
		}
		if more {
			slog.Warn("recluster: --run-now drain cap reached with jobs still pending", "cap", drainCap)
		}
		fmt.Fprintf(stdout, "Ran %d jobs.\n", ran)
	}

	return 0
}

// runEmbedBackfill embeds historical articles that are missing an embedding
// for the configured model, newest first, until the archive is exhausted, the
// --limit is reached, or the process is interrupted.
func runEmbedBackfill(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("embed-backfill", flag.ContinueOnError)
	batchSize := fs.Int("batch-size", 64, "articles embedded per batch")
	limit := fs.Int("limit", 0, "maximum articles to embed (0 means all)")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "edition embed-backfill: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *batchSize <= 0 {
		fmt.Fprintln(stderr, "edition embed-backfill: --batch-size must be positive")
		return 2
	}
	if *limit < 0 {
		fmt.Fprintln(stderr, "edition embed-backfill: --limit must not be negative")
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "edition embed-backfill: load config: %v\n", err)
		return 1
	}
	if strings.TrimSpace(cfg.OpenAIAPIKey) == "" {
		fmt.Fprintln(stderr, "edition embed-backfill: OPENAI_API_KEY is required")
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := openDatabase(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "edition embed-backfill: %v\n", err)
		return 1
	}
	defer d.Close()

	client := openai.NewClient(cfg.OpenAIBaseURL, cfg.OpenAIAPIKey, nil)
	embedder := clustering.NewArticleEmbedder(d, client, jobs.NewQueue(d), cfg.EmbedModel)

	embedded := 0
	for *limit == 0 || embedded < *limit {
		batch := *batchSize
		if *limit > 0 {
			if remaining := *limit - embedded; batch > remaining {
				batch = remaining
			}
		}
		count, err := embedder.EmbedArchiveBatch(ctx, batch)
		if err != nil {
			fmt.Fprintf(stderr, "edition embed-backfill: %v\n", err)
			return 1
		}
		if count == 0 {
			break
		}
		embedded += count
		fmt.Fprintf(stdout, "Embedded %d (%d total).\n", count, embedded)
	}

	fmt.Fprintf(stdout, "Backfill complete: %d embedded in this run.\n", embedded)
	return 0
}

// splitCSV splits a comma-separated flag value, trimming whitespace and
// dropping empty entries.
func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values
}
