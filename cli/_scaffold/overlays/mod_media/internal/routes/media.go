package routes

import (
	"fmt"
	"strconv"
	"time"

	"lemmego.org/app"
	"lemmego.org/media"
	mediaprovider "lemmego.org/media/provider"
)

// MediaRoutes is the worked example: an image that is decoded, resized and
// stripped of its metadata before it is stored, and a document stored as it
// was sent.
func MediaRoutes(a app.App) {
	a.Router().Post("/media/upload", uploadImage)
	a.Router().Post("/media/attachments", uploadAttachment)
}

// uploadAttachment stores a PDF or an image as it was sent, with c.Store:
// the rules are checked against the file's content rather than its name, the
// stored name is random with the extension of what the bytes are, and the
// file is streamed to the disk rather than read into memory. A failed rule
// comes back as a 422 with the field's message.
//
// Use it for documents. An image a page will show goes through uploadImage,
// because c.Store keeps the bytes — and a photograph's GPS coordinates —
// exactly as they arrived.
func uploadAttachment(c app.Context) error {
	stored, err := c.Store("file", "public", "attachments",
		app.MaxSize(10<<20), app.FileTypes("application/pdf", "image/*"))
	if err != nil {
		return err
	}
	// Keep stored.Path in a row; stored.URL is where the public disk serves
	// it, built from APP_URL whenever it is needed.
	return c.JSON(app.M{"path": stored.Path, "url": stored.URL, "size": stored.Size})
}

// uploadImage ingests one image and answers with the paths it wrote.
//
// **The submitted bytes are never stored.** That is the whole reason to go
// through the pipeline rather than c.Store: every rendition is
// decoded and re-encoded, which discards the metadata it arrived with — so a
// photograph does not publish the coordinates it was taken at, and a
// 4096-pixel upload does not get served into a 48-pixel slot on every page.
//
// That includes the full-size one, which is kept here as a re-encoded
// rendition rather than as the upload. The two other policies are a
// decision, not a convenience: media.RawOriginal stores the submitted bytes
// and therefore their metadata, and media.NoOriginal writes the conversions
// only — which is what an avatar wants, where no page shows the upload at
// its own size and keeping it is storage spent on nothing.
func uploadImage(c app.Context) error {
	manager, ok := app.Lookup[*media.Manager](c.App())
	if !ok {
		return fmt.Errorf("no media manager: add plugins.Media() to LoadProviders")
	}

	file, header, err := c.FormFile("image")
	if err != nil {
		return c.SetStatus(422).JSON(app.M{"error": "send one file as the `image` field"})
	}
	defer file.Close()

	// The stored name is derived here and never taken from the upload. A
	// client-supplied filename decides a path, and the extension is decided
	// by the encoder each rendition actually used — which for an automatic
	// format is not known until the pixels have been read.
	base := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)

	result, err := manager.Ingest(c, file, media.Request{
		Dir:  "uploads",
		Base: base,

		// Two renditions, which is the shape almost every application wants:
		// one to display and one for a list or an avatar. The thumbnail is
		// what makes a feed cheap, and generating it on upload rather than on
		// request is what keeps it cheap.
		// Left at the default, which re-encodes. Named rather than omitted
		// because it is the field that decides whether EXIF survives.
		Original: media.CleanOriginal,

		Conversions: []media.Conversion{
			{Name: "lg", Width: 2000, Fit: media.FitInside},
			{Name: "sm", Width: 400, Fit: media.FitCover, Height: 400},
		},
	})
	if err != nil {
		// Includes the refusals that are the point of the guard: an image
		// whose header claims more pixels than the ceiling allows is
		// rejected before anything is allocated, because a few kilobytes of
		// deflate can ask for ten gigabytes of RGBA.
		return c.SetStatus(422).JSON(app.M{"error": err.Error()})
	}

	// Each rendition's URL comes from the disk it was written to: APP_URL
	// and /storage/ for the public disk, the bucket's public address for a
	// cloud one. Width and height are returned so a template can set them on
	// the <img>; without them the page reflows as each image lands, which is
	// the layout shift a Lighthouse score complains about.
	disk, err := c.Disk(mediaDisk(c))
	if err != nil {
		return err
	}
	variants := make([]app.M, 0, len(result.Variants))
	for _, v := range result.Variants {
		url, err := disk.URL(c, v.Path)
		if err != nil {
			return err
		}
		variants = append(variants, app.M{
			"name":   v.Name,
			"path":   v.Path,
			"url":    url,
			"width":  v.Width,
			"height": v.Height,
		})
	}

	return c.JSON(app.M{
		"uploaded": header.Filename,
		"variants": variants,
	})
}

// mediaDisk is the disk the pipeline writes to: MEDIA_DISK, "public" unless
// the environment says otherwise (see internal/plugins/media.go).
func mediaDisk(c app.Context) string {
	if cfg, ok := app.Lookup[*mediaprovider.Config](c.App()); ok && cfg.Disk != "" {
		return cfg.Disk
	}
	return "public"
}
