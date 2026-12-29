package herdr

func parseScreenImages(v any) []ScreenImage {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]ScreenImage, 0, len(list))
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		idF, okID := m["id"].(float64)
		url, _ := m["url"].(string)
		if !okID || idF <= 0 || url == "" {
			continue
		}
		img := ScreenImage{
			ID:  uint32(idF),
			URL: url,
		}
		if v, ok := m["p"].(float64); ok && v > 0 {
			img.Placement = uint32(v)
		}
		if v, ok := m["w"].(float64); ok && v > 0 {
			img.Width = int(v)
		}
		if v, ok := m["h"].(float64); ok && v > 0 {
			img.Height = int(v)
		}
		if v, ok := m["cols"].(float64); ok && v > 0 {
			img.Cols = int(v)
		}
		if v, ok := m["rows"].(float64); ok && v > 0 {
			img.Rows = int(v)
		}
		out = append(out, img)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func screenImagesFromRead(rd map[string]any, patched bool) screenImagesUpdate {
	if rd != nil {
		if v, has := rd["images"]; has {
			return screenImagesUpdate{set: true, imgs: parseScreenImages(v)}
		}
	}
	// On a patch frame that omitted "images", keep the previously received placements.
	if patched {
		return screenImagesUpdate{}
	}
	return screenImagesUpdate{set: true}
}

func pushScreenImages(j map[string]any, patched bool) screenImagesUpdate {
	rd, _ := j["read"].(map[string]any)
	return screenImagesFromRead(rd, patched)
}

func sameScreenImages(a, b []ScreenImage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
