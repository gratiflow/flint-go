package main

import (
	"github.com/assurrussa/gouploads/host"

	"github.com/gratiflow/flint-go/integrations/mediaresizer"
	"github.com/gratiflow/flint-go/resource"
)

func savedVideoProcessing(file host.File, original string) resource.ProcessingResult {
	return mediaresizer.SavedProcessing(file, original)
}
