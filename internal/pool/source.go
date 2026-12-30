package pool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

const (
	fetchTimeout = time.Minute
	maxListBytes = 64 << 20
)

// FetchList downloads a proxy list. Its errors leave out the URL, which may
// contain a token.
func FetchList(ctx context.Context, listURL, protocol string) (List, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return List{}, withoutURL(err)
	}
	// Environment proxies are ignored, since one of them may be rexy itself.
	client := &http.Client{Timeout: fetchTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return List{}, withoutURL(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return List{}, fmt.Errorf("the server returned %d", res.StatusCode)
	}
	list, err := ReadList(http.MaxBytesReader(nil, res.Body, maxListBytes), ListOptions{Protocol: protocol})
	if err != nil {
		return List{}, err
	}
	if len(list.Endpoints) == 0 {
		return list, errors.New("no usable proxies in the list")
	}
	return list, nil
}

func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// ImportSource stores a fetched list. Proxies that left the list go away too,
// unless they still work.
func ImportSource(ctx context.Context, st *store.Store, provider string, sourceID int64, list List) (store.ImportResult, error) {
	res, err := st.ImportEndpoints(ctx, provider, list.Endpoints, store.ImportOptions{SourceID: sourceID})
	if err != nil {
		return res, err
	}
	return res, st.SaveSourceFetch(ctx, sourceID, "")
}
