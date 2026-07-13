package opendart

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	dartsync "github.com/PARKPARKWOO/dart-cli/domains/sync"
)

type syncRunner interface {
	Run(context.Context) (dartsync.RunSummary, error)
}

type syncCommandDeps struct {
	buildEnv      func(string) (registry.Env, error)
	newFileStore  func(string) (*dartsync.FileStore, error)
	newRunner     func(*dartsync.FileStore, registry.Env, dartsync.RunnerOptions, dartsync.Clock) (syncRunner, error)
	computeStatus func(*dartsync.FileStore, *corpcache.Cache, time.Time) (dartsync.Status, error)
	clock         dartsync.Clock
}

func productionSyncCommandDeps() syncCommandDeps {
	clock := dartsync.SystemClock{}
	return syncCommandDeps{
		buildEnv:     BuildEnv,
		newFileStore: dartsync.NewFileStore,
		newRunner: func(store *dartsync.FileStore, env registry.Env, options dartsync.RunnerOptions, clock dartsync.Clock) (syncRunner, error) {
			return dartsync.NewRunner(store, env, options, clock)
		},
		computeStatus: dartsync.ComputeStatus,
		clock:         clock,
	}
}

func newSyncCmdWithDeps(deps syncCommandDeps) *cobra.Command {
	var cacheDir string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "상장사 DART 데이터를 로컬 캐시로 동기화",
	}
	cmd.PersistentFlags().StringVar(&cacheDir, "cache-dir", "", "sync cache directory (default: OPENDART_CACHE_DIR or ~/.local/share/opendart-cache)")
	cmd.AddCommand(newSyncRunCmd(deps, &cacheDir), newSyncStatusCmd(deps, &cacheDir))
	return cmd
}

func newSyncRunCmd(deps syncCommandDeps, cacheDir *string) *cobra.Command {
	var budget int
	cmd := &cobra.Command{
		Use:   "run",
		Short: "증분 갱신 후 남은 예산으로 백필을 실행",
		Args:  syncNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if budget < 1 || budget > 20_000 {
				return &usageError{fmt.Errorf("--budget must be between 1 and 20000, got %d", budget)}
			}
			profile, _ := cmd.Flags().GetString("profile")
			env, err := deps.buildEnv(profile)
			if err != nil {
				return err
			}
			store, err := deps.newFileStore(*cacheDir)
			if err != nil {
				return err
			}
			runner, err := deps.newRunner(store, env, dartsync.RunnerOptions{Budget: budget}, deps.clock)
			if err != nil {
				return err
			}
			summary, err := runner.Run(cmd.Context())
			if err != nil {
				// A non-stop failure (e.g. incremental failed but backfill
				// still spent budget) leaves a populated, useful summary
				// alongside the error. Print it to stderr so a cron operator
				// keeps visibility into what actually happened; stdout stays
				// reserved for success output. Runner.Run sets StartedAt as
				// its first action, before it ever acquires the run lock, so
				// StartedAt is empty only when Run returned via its top-level
				// nil-receiver guard without doing any work at all; every
				// other return path (including lock acquisition failures)
				// populates it. That's what distinguishes a meaningful
				// summary worth printing from a zero-value one.
				if summary.StartedAt != "" {
					_ = emitTo(cmd.ErrOrStderr(), cmd, summary)
				}
				return err
			}
			return emit(cmd, summary)
		},
	}
	cmd.Flags().IntVar(&budget, "budget", dartsync.DefaultBudget, "maximum sync API attempts for the KST day (1..20000)")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageError{err}
	})
	return cmd
}

func newSyncStatusCmd(deps syncCommandDeps, cacheDir *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "API 호출 없이 로컬 sync 진행률을 표시",
		Args:  syncNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			profile, _ := cmd.Flags().GetString("profile")
			env, err := deps.buildEnv(profile)
			if err != nil {
				return err
			}
			store, err := deps.newFileStore(*cacheDir)
			if err != nil {
				return err
			}
			status, err := deps.computeStatus(store, env.Cache, deps.clock.Now())
			if err != nil {
				return err
			}
			return emit(cmd, status)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageError{err}
	})
	return cmd
}

func syncNoArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return &usageError{err}
	}
	return nil
}
