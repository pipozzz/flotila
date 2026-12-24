package app

// SeedTask is the prestart task that fills a service's volumes marked
// seed from the app's image (render.seedTask).
const SeedTask = "flotila-seed"

// SeedVolumes are the service's volumes filled from the image when empty.
func (sv *Service) SeedVolumes() []Volume {
	var out []Volume
	for _, v := range sv.Volumes {
		if v.Seed {
			out = append(out, v)
		}
	}
	return out
}
