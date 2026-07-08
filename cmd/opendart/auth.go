package opendart

import (
	"bufio"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/PARKPARKWOO/dart-cli/core/config"
	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/secrets"
)

func resolveProfile(cmd *cobra.Command, readOnly bool) (config.Profile, error) {
	name, _ := cmd.Flags().GetString("profile")
	cfg, err := config.Load(config.Path())
	if err != nil {
		// zero-config: config 없으면 default 프로파일을 만들어 저장
		cfg = &config.Config{DefaultProfile: "default", Profiles: map[string]config.Profile{
			"default": {Name: "default", SecretStore: "keychain"},
		}}
		if !readOnly {
			if err := cfg.Save(config.Path()); err != nil {
				return config.Profile{}, err
			}
		}
	}
	return cfg.Resolve(name)
}

func newAuthCmd() *cobra.Command {
	root := &cobra.Command{Use: "auth", Short: "API 키 관리"}
	root.AddCommand(&cobra.Command{
		Use:   "set-key",
		Short: "DART API 키 저장 (값은 stdin — argv 금지)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := resolveProfile(cmd, false)
			if err != nil {
				return &usageError{err}
			}
			store, err := openStore(p)
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.ErrOrStderr(), "DART API key (stdin): ")
			sc := bufio.NewScanner(cmd.InOrStdin())
			if !sc.Scan() {
				return &usageError{errors.New("no key on stdin")}
			}
			k := strings.TrimSpace(sc.Text())
			if len(k) != 40 {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: DART keys are 40 chars; got %d\n", len(k))
			}
			return store.Set("profile/"+p.Name+"/api_key", k)
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "키 존재 여부 (값은 항상 마스킹)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := resolveProfile(cmd, true)
			if err != nil {
				return &usageError{err}
			}
			store, err := openStore(p)
			if err != nil {
				return err
			}
			_, err = store.Get("profile/" + p.Name + "/api_key")
			state := "present ***"
			if errors.Is(err, secrets.ErrNotFound) {
				state = "MISSING"
			} else if err != nil {
				state = "error"
				fmt.Fprintln(cmd.ErrOrStderr(), "store error:", redact.Apply(err.Error()))
			}
			return emit(cmd, map[string]any{"profile": p.Name, "store": p.SecretStore, "api_key": state})
		},
	})
	return root
}
