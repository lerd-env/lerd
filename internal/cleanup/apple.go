package cleanup

import (
	"encoding/json"
	"fmt"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// On Apple's runtime the images live in its own store, so each seam reads
// that store instead of podman's while it is the chosen runtime.
func init() {
	podmanScan, podmanContainers, podmanRemove, podmanStore, podmanLayers := scanImages, containerImages, removeImage, readStoreBytes, imageLayers
	// lerd builds no image on Apple's runtime, so no image there is another's base.
	imageLayers = func(ids []string) (map[string][]string, error) {
		if config.AppleContainers() {
			return map[string][]string{}, nil
		}
		return podmanLayers(ids)
	}
	scanImages = func() ([]image, error) {
		if config.AppleContainers() {
			return appleImages()
		}
		return podmanScan()
	}
	containerImages = func() []string {
		if config.AppleContainers() {
			return appleContainerImages()
		}
		return podmanContainers()
	}
	removeImage = func(id string) error {
		if config.AppleContainers() {
			return podman.AppleCmd("image", "delete", id).Run()
		}
		return podmanRemove(id)
	}
	readStoreBytes = func() int64 {
		if config.AppleContainers() {
			return appleStoreBytes()
		}
		return podmanStore()
	}
}

type appleImage struct {
	ID            string `json:"id"`
	Configuration struct {
		Name string `json:"name"`
	} `json:"configuration"`
	Variants []struct {
		Size   int64 `json:"size"`
		Config struct {
			Config struct {
				Labels map[string]string `json:"Labels"`
			} `json:"config"`
		} `json:"config"`
	} `json:"variants"`
}

type appleContainerRef struct {
	Configuration struct {
		Image struct {
			Reference string `json:"reference"`
		} `json:"image"`
	} `json:"configuration"`
}

func appleImages() ([]image, error) {
	out, err := podman.AppleCmd("image", "list", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("container image list: %w", err)
	}
	return parseAppleImages(out, appleContainerImages())
}

// parseAppleImages sizes an image by the variants it holds. Apple reports no
// shared layers, so an image is charged its whole size, as podman's own list
// does before df corrects it.
func parseAppleImages(out []byte, inUse []string) ([]image, error) {
	var list []appleImage
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("parsing container image list: %w", err)
	}
	used := map[string]int{}
	for _, ref := range inUse {
		used[canonRef(ref)]++
	}
	imgs := make([]image, 0, len(list))
	for _, a := range list {
		img := image{ID: a.ID, Names: []string{a.Configuration.Name}, Containers: used[canonRef(a.Configuration.Name)]}
		for _, v := range a.Variants {
			img.Size += v.Size
			if img.Labels == nil {
				img.Labels = v.Config.Config.Labels
			}
		}
		imgs = append(imgs, img)
	}
	return imgs, nil
}

func appleContainerImages() []string {
	out, err := podman.AppleCmd("ls", "-a", "--format", "json").Output()
	if err != nil {
		return nil
	}
	var list []appleContainerRef
	if json.Unmarshal(out, &list) != nil {
		return nil
	}
	refs := make([]string, 0, len(list))
	for _, c := range list {
		refs = append(refs, c.Configuration.Image.Reference)
	}
	return refs
}

func appleStoreBytes() int64 {
	out, err := podman.AppleCmd("system", "df", "--format", "json").Output()
	if err != nil {
		return 0
	}
	var df struct {
		Images struct {
			SizeInBytes int64 `json:"sizeInBytes"`
		} `json:"images"`
	}
	if json.Unmarshal(out, &df) != nil {
		return 0
	}
	return df.Images.SizeInBytes
}
