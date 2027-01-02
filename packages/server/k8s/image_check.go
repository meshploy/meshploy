package k8s

import (
	"context"
	"sync"

	"k8s.io/client-go/kubernetes"
)

// ImageCheck says whether a namespace's pods may run an image, with an error
// that says why not.
type ImageCheck func(ctx context.Context, namespace, image string) error

var (
	imageCheckMu sync.RWMutex
	imageChecks  = map[kubernetes.Interface]ImageCheck{}
)

// CheckImagesIn has every app, database and job made through client ask check
// before it is applied. It is here rather than where images are chosen because
// an image arrives by many ways (a form, a stack's file, a template, a level
// below), and all of them end in these few calls.
func CheckImagesIn(client kubernetes.Interface, check ImageCheck) {
	imageCheckMu.Lock()
	defer imageCheckMu.Unlock()
	imageChecks[client] = check
}

// CheckImage asks client's check, when it has one.
func CheckImage(ctx context.Context, client kubernetes.Interface, namespace, image string) error {
	imageCheckMu.RLock()
	check := imageChecks[client]
	imageCheckMu.RUnlock()
	if check == nil {
		return nil
	}
	return check(ctx, namespace, image)
}
