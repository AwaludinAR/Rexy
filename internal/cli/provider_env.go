package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/AwaludinAR/rexy/internal/store"
)

const (
	providerAdapterEnv  = "REXY_PROVIDER_ADAPTER"
	providerEndpointEnv = "REXY_PROVIDER_ENDPOINT"
	providerAccountEnv  = "REXY_PROVIDER_ACCOUNT"
	providerPasswordEnv = "REXY_PROVIDER_PASSWORD"

	// envProviderName is fixed so that a restart updates the same provider.
	envProviderName = "main"
)

// saveEnvProvider saves the provider that the environment describes and returns
// what it did, or "" if nothing changed. Values left out get their defaults
// instead of the stored ones, so the environment always decides.
func saveEnvProvider(ctx context.Context, st *store.Store) (string, error) {
	in := providerInput{
		Name:     envProviderName,
		Adapter:  strings.TrimSpace(os.Getenv(providerAdapterEnv)),
		Endpoint: os.Getenv(providerEndpointEnv),
		Account:  os.Getenv(providerAccountEnv),
		Password: os.Getenv(providerPasswordEnv),
	}
	if in.Adapter == "" {
		return "", nil
	}
	if _, err := findAdapter(in.Adapter); err != nil {
		return "", fmt.Errorf("%s: %w", providerAdapterEnv, err)
	}
	var missing []string
	switch {
	case in.pooled():
	case in.remote():
		if strings.TrimSpace(in.Endpoint) == "" {
			missing = append(missing, providerEndpointEnv)
		}
	default:
		if strings.TrimSpace(in.Account) == "" {
			missing = append(missing, providerAccountEnv)
		}
		if in.Password == "" {
			missing = append(missing, providerPasswordEnv)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("%s also needs %s", providerAdapterEnv, strings.Join(missing, " and "))
	}
	if err := normalizeProviderInput(&in); err != nil {
		return "", fmt.Errorf("provider from the environment: %w", err)
	}

	stored, err := findProvider(ctx, st, in.Name)
	if err != nil {
		return "", err
	}
	change := "added"
	if stored != nil {
		change = describeUpdate(*stored, in)
	}
	if change != providerUnchanged {
		if err := st.UpsertProvider(ctx, in.provider()); err != nil {
			return "", err
		}
	}
	if _, err := setFirstDefault(ctx, st, in.Name); err != nil {
		return "", err
	}
	if change == providerUnchanged {
		return "", nil
	}
	return fmt.Sprintf("provider %q %s (from the environment)", in.Name, change), nil
}
