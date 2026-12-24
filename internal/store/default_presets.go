package store

import (
	"errors"
	"fmt"

	"github.com/geodro/lerd/internal/config"
)

// RefreshDefaultPresets caches every service the store marks as a default, installed
// or not. Without force a copy younger than a day is left alone. One failed fetch
// does not stop the others, and leaves the copy already cached.
func (c *Client) RefreshDefaultPresets(force bool) error {
	idx, err := c.FetchServiceIndex()
	if err != nil {
		return err
	}
	var errs []error
	found, complete := false, true
	for _, e := range idx.Services {
		if !e.Default {
			continue
		}
		found = true
		if !force && config.StorePresetFresh(e.Name) {
			continue
		}
		data, err := c.fetch(e.Name + ".yaml")
		if err != nil {
			errs = append(errs, err)
			complete = complete && config.PresetExists(e.Name)
			continue
		}
		if err := config.SaveStorePreset(e.Name, data); err != nil {
			errs = append(errs, fmt.Errorf("service %q: %w", e.Name, err))
			// One this binary refuses was never installed by it, so the set it can
			// run is still complete. A copy that could not be written is missing.
			refused := config.ValidatePresetYAML(data, e.Name) != nil
			complete = complete && (refused || config.PresetExists(e.Name))
			continue
		}
		c.fetchServiceIcon(e.Name)
	}
	if !found {
		return errors.New("the service store lists no default services")
	}
	if complete {
		errs = append(errs, config.MarkDefaultPresetsCached())
	}
	return errors.Join(errs...)
}
