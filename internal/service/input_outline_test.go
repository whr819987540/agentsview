package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInputOutlinePreviewSkipsPastedImages(t *testing.T) {
	t.Parallel()
	image := "![image](asset://" + strings.Repeat("a", 64) + ".png)"
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"image before text", image + "\n\nThe legend covers the bars.", "The legend covers the bars."},
		{"unavailable image", "[image unavailable]\n" + image + "\n\nCompare both.", "Compare both."},
		{"image example in the text", "Use " + image + " here.", "Use " + image + " here."},
		{"only an image", image, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			item, ok := inputOutlineItem(3, "2026-01-01T00:00:00Z", tt.content)
			assert.Equal(t, tt.want != "", ok)
			assert.Equal(t, tt.want, item.Preview)
		})
	}
}
