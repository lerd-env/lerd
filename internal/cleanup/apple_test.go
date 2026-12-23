package cleanup

import "testing"

func TestParseAppleImagesCountsTheContainersHoldingEach(t *testing.T) {
	out := `[
	 {"id":"aaa","configuration":{"name":"docker.io/library/mysql:8.4.13.1"},"variants":[{"size":100,"config":{"config":{"Labels":{"x":"y"}}}},{"size":50}]},
	 {"id":"bbb","configuration":{"name":"docker.io/library/mysql:8.4"},"variants":[{"size":150}]}
	]`
	imgs, err := parseAppleImages([]byte(out), []string{"docker.io/library/mysql:8.4.13.1"})
	if err != nil || len(imgs) != 2 {
		t.Fatalf("imgs = %+v, err = %v", imgs, err)
	}
	if imgs[0].Size != 150 || imgs[0].Containers != 1 || imgs[0].Labels["x"] != "y" {
		t.Errorf("in-use image = %+v", imgs[0])
	}
	if imgs[1].Containers != 0 || imgs[1].Names[0] != "docker.io/library/mysql:8.4" {
		t.Errorf("unused image = %+v", imgs[1])
	}
}
