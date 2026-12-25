//go:build linux && cgo

package main

/*
#cgo pkg-config: gtk+-3.0 gio-2.0 gdk-pixbuf-2.0
#include <gtk/gtk.h>
#include <gio/gio.h>
#include <gdk-pixbuf/gdk-pixbuf.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

typedef struct {
    char *path;
    char *ext;
    int is_dir;
    int is_drive;
    int is_local;
    int size_px;

    uint8_t *out_buf;
    int out_len;
    int ok;

    pthread_mutex_t mu;
    pthread_cond_t cond;
    int done;
    int refs;
} LdqLinuxIconJob;

static void ldq_icon_job_unref(LdqLinuxIconJob *job) {
    if (!job) return;
    int destroy = 0;
    pthread_mutex_lock(&job->mu);
    job->refs--;
    if (job->refs <= 0) {
        destroy = 1;
    }
    pthread_mutex_unlock(&job->mu);
    if (destroy) {
        pthread_cond_destroy(&job->cond);
        pthread_mutex_destroy(&job->mu);
        free(job->path);
        free(job->ext);
        if (job->out_buf) {
            free(job->out_buf);
        }
        free(job);
    }
}

static GIcon *ldq_resolve_linux_gicon(const LdqLinuxIconJob *job) {
    if (job->is_drive) {
        if (job->is_local && job->path && job->path[0] != '\0' && strcmp(job->path, "/") != 0) {
            GFile *file = g_file_new_for_path(job->path);
            if (file) {
                GFileInfo *info = g_file_query_info(file, G_FILE_ATTRIBUTE_STANDARD_ICON,
                                                    G_FILE_QUERY_INFO_NONE, NULL, NULL);
                if (info) {
                    GIcon *ic = g_file_info_get_icon(info);
                    if (ic && G_IS_THEMED_ICON(ic)) {
                        const gchar *const *names = g_themed_icon_get_names(G_THEMED_ICON(ic));
                        if (names && names[0] &&
                            (g_str_has_prefix(names[0], "drive-") ||
                             g_str_has_prefix(names[0], "media-") ||
                             g_str_has_prefix(names[0], "computer"))) {
                            g_object_ref(ic);
                            g_object_unref(info);
                            g_object_unref(file);
                            return ic;
                        }
                    }
                    g_object_unref(info);
                }
                g_object_unref(file);
            }
        }
        return g_themed_icon_new_with_default_fallbacks("drive-harddisk");
    }

    if (job->is_dir) {
        if (job->is_local && job->path && job->path[0] != '\0' && g_file_test(job->path, G_FILE_TEST_EXISTS)) {
            GFile *file = g_file_new_for_path(job->path);
            if (file) {
                GFileInfo *info = g_file_query_info(file, G_FILE_ATTRIBUTE_STANDARD_ICON,
                                                    G_FILE_QUERY_INFO_NONE, NULL, NULL);
                if (info) {
                    GIcon *ic = g_file_info_get_icon(info);
                    if (ic) {
                        g_object_ref(ic);
                        g_object_unref(info);
                        g_object_unref(file);
                        return ic;
                    }
                    g_object_unref(info);
                }
                g_object_unref(file);
            }
        }
        return g_themed_icon_new_with_default_fallbacks("folder");
    }

    if (job->is_local && job->path && job->path[0] != '\0' && g_file_test(job->path, G_FILE_TEST_EXISTS)) {
        GFile *file = g_file_new_for_path(job->path);
        if (file) {
            GFileInfo *info = g_file_query_info(file, G_FILE_ATTRIBUTE_STANDARD_ICON,
                                                G_FILE_QUERY_INFO_NONE, NULL, NULL);
            if (info) {
                GIcon *ic = g_file_info_get_icon(info);
                if (ic) {
                    g_object_ref(ic);
                    g_object_unref(info);
                    g_object_unref(file);
                    return ic;
                }
                g_object_unref(info);
            }
            g_object_unref(file);
        }
    }

    const char *ext = (job->ext && job->ext[0] != '\0') ? job->ext : "";
    gchar *dummy = NULL;
    if (ext[0] == '.') {
        dummy = g_strdup_printf("file%s", ext);
    } else if (ext[0] != '\0') {
        dummy = g_strdup_printf("file.%s", ext);
    } else if (job->path && job->path[0] != '\0') {
        dummy = g_path_get_basename(job->path);
    } else {
        dummy = g_strdup("file");
    }

    gboolean uncertain = FALSE;
    gchar *ctype = g_content_type_guess(dummy, NULL, 0, &uncertain);
    g_free(dummy);
    if (ctype) {
        GIcon *ic = g_content_type_get_icon(ctype);
        g_free(ctype);
        if (ic) {
            return ic;
        }
    }
    return g_themed_icon_new_with_default_fallbacks("text-x-generic");
}

static GdkPixbuf *ldq_load_icon_pixbuf(GtkIconTheme *theme, GIcon *icon, int size_px) {
    if (!theme || !icon) return NULL;
    const GtkIconLookupFlags flags = GTK_ICON_LOOKUP_USE_BUILTIN | GTK_ICON_LOOKUP_FORCE_SIZE;
    GtkIconInfo *info = gtk_icon_theme_lookup_by_gicon_for_scale(theme, icon, size_px, 1, flags);
    if (!info) return NULL;
    GError *err = NULL;
    GdkPixbuf *pb = gtk_icon_info_load_icon(info, &err);
    g_object_unref(info);
    if (err) {
        g_error_free(err);
    }
    return pb;
}

static void ldq_extract_icon_impl(LdqLinuxIconJob *job) {
    if (!job || job->size_px <= 0 || job->size_px > 256) return;

    GtkIconTheme *theme = NULL;
    gboolean unref_theme = FALSE;
    if (gdk_display_get_default() != NULL) {
        theme = gtk_icon_theme_get_default();
    }
    if (!theme) {
        theme = gtk_icon_theme_new();
        unref_theme = TRUE;
    }
    if (!theme) return;

    GIcon *gicon = ldq_resolve_linux_gicon(job);
    GdkPixbuf *pb = ldq_load_icon_pixbuf(theme, gicon, job->size_px);
    if (gicon) g_object_unref(gicon);

    if (!pb) {
        const char *fallback_name = job->is_drive ? "drive-harddisk" : (job->is_dir ? "folder" : "text-x-generic");
        GIcon *fb = g_themed_icon_new_with_default_fallbacks(fallback_name);
        pb = ldq_load_icon_pixbuf(theme, fb, job->size_px);
        if (fb) g_object_unref(fb);
    }
    if (!pb) {
        GIcon *fb2 = g_themed_icon_new_with_default_fallbacks("text-x-generic");
        pb = ldq_load_icon_pixbuf(theme, fb2, job->size_px);
        if (fb2) g_object_unref(fb2);
    }

    if (unref_theme) {
        g_object_unref(theme);
    }
    if (!pb) return;

    if (gdk_pixbuf_get_width(pb) != job->size_px || gdk_pixbuf_get_height(pb) != job->size_px) {
        GdkPixbuf *scaled = gdk_pixbuf_scale_simple(pb, job->size_px, job->size_px, GDK_INTERP_BILINEAR);
        g_object_unref(pb);
        pb = scaled;
    }
    if (!pb) return;

    gchar *png_buf = NULL;
    gsize png_len = 0;
    GError *err = NULL;
    gboolean saved = gdk_pixbuf_save_to_buffer(pb, &png_buf, &png_len, "png", &err, NULL);
    g_object_unref(pb);
    if (err) {
        g_error_free(err);
    }
    if (!saved || !png_buf || png_len == 0 || png_len > (2 * 1024 * 1024)) {
        if (png_buf) g_free(png_buf);
        return;
    }

    uint8_t *copy = (uint8_t *)malloc(png_len);
    if (!copy) {
        g_free(png_buf);
        return;
    }
    memcpy(copy, png_buf, png_len);
    g_free(png_buf);

    job->out_buf = copy;
    job->out_len = (int)png_len;
    job->ok = 1;
}

static gboolean ldq_extract_icon_on_main(gpointer data) {
    LdqLinuxIconJob *job = (LdqLinuxIconJob *)data;
    ldq_extract_icon_impl(job);
    pthread_mutex_lock(&job->mu);
    job->done = 1;
    pthread_cond_signal(&job->cond);
    pthread_mutex_unlock(&job->mu);
    ldq_icon_job_unref(job);
    return G_SOURCE_REMOVE;
}

static int ldq_extract_linux_file_icon_png(
    const char *path,
    const char *ext,
    int is_dir,
    int is_drive,
    int is_local,
    int size_px,
    uint8_t **out_buf,
    int *out_len
) {
    if (!out_buf || !out_len || size_px <= 0 || size_px > 256) {
        return 0;
    }
    *out_buf = NULL;
    *out_len = 0;

    LdqLinuxIconJob *job = (LdqLinuxIconJob *)calloc(1, sizeof(LdqLinuxIconJob));
    if (!job) return 0;
    job->path = path ? strdup(path) : strdup("");
    job->ext = ext ? strdup(ext) : strdup("");
    job->is_dir = is_dir;
    job->is_drive = is_drive;
    job->is_local = is_local;
    job->size_px = size_px;
    pthread_mutex_init(&job->mu, NULL);
    pthread_cond_init(&job->cond, NULL);
    job->refs = 1;

    GMainContext *main_ctx = g_main_context_default();
    if (gtk_main_level() > 0 && main_ctx && !g_main_context_is_owner(main_ctx)) {
        job->refs = 2;
        g_main_context_invoke(main_ctx, ldq_extract_icon_on_main, job);

        struct timespec ts;
        clock_gettime(CLOCK_REALTIME, &ts);
        ts.tv_sec += 2;
        pthread_mutex_lock(&job->mu);
        while (!job->done) {
            if (pthread_cond_timedwait(&job->cond, &job->mu, &ts) != 0) {
                break;
            }
        }
        int ok = job->done && job->ok && job->out_buf && job->out_len > 0;
        if (ok) {
            *out_buf = job->out_buf;
            *out_len = job->out_len;
            job->out_buf = NULL;
            job->out_len = 0;
        }
        pthread_mutex_unlock(&job->mu);
        ldq_icon_job_unref(job);
        return ok;
    }

    if (gdk_display_get_default() == NULL) {
        gtk_init_check(NULL, NULL);
    }
    ldq_extract_icon_impl(job);
    int ok = job->ok && job->out_buf && job->out_len > 0;
    if (ok) {
        *out_buf = job->out_buf;
        *out_len = job->out_len;
        job->out_buf = NULL;
        job->out_len = 0;
    }
    ldq_icon_job_unref(job);
    return ok;
}
*/
import "C"

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	linuxIconSizePx  = 32
	linuxIconTTL     = 5 * time.Minute
	linuxIconDataURL = "data:image/png;base64,"
)

type FileIconRequest struct {
	Key     string `json:"key"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	IsDrive bool   `json:"isDrive"`
	IsLocal bool   `json:"isLocal"`
}

type cachedLinuxIconEntry struct {
	dataURL   string
	fetchedAt time.Time
}

type winShellIconCache struct {
	mu        sync.RWMutex
	extractMu sync.Mutex
	entries   map[string]cachedLinuxIconEntry
}

func newWinShellIconCache() *winShellIconCache {
	return &winShellIconCache{
		entries: make(map[string]cachedLinuxIconEntry),
	}
}

func (c *winShellIconCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]cachedLinuxIconEntry)
	c.mu.Unlock()
}

func (c *winShellIconCache) Close() {}

func resolveLinuxIconCacheKey(req FileIconRequest) string {
	switch {
	case req.IsDrive && req.IsLocal:
		return "drive:local:" + filepath.Clean(req.Path)
	case req.IsDrive && !req.IsLocal:
		return "drive:remote"
	case req.IsDir && req.IsLocal:
		return "dir:local:" + filepath.Clean(req.Path)
	case req.IsDir && !req.IsLocal:
		return "dir:generic"
	default:
		ext := strings.ToLower(filepath.Ext(req.Path))
		if ext == "" && strings.HasPrefix(strings.TrimSpace(req.Key), "ext:") {
			ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.Key), "ext:"))
		}
		if req.IsLocal && strings.HasPrefix(strings.TrimSpace(req.Key), "path:local:") {
			return "path:local:" + filepath.Clean(req.Path)
		}
		return "ext:" + ext
	}
}

func (c *winShellIconCache) extractDataURL(req FileIconRequest) string {
	cleanPath := strings.TrimSpace(req.Path)
	ext := strings.ToLower(filepath.Ext(cleanPath))
	if ext == "" && strings.HasPrefix(strings.TrimSpace(req.Key), "ext:") {
		ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.Key), "ext:"))
	}

	cPath := C.CString(cleanPath)
	defer C.free(unsafe.Pointer(cPath))
	cExt := C.CString(ext)
	defer C.free(unsafe.Pointer(cExt))

	var isDirInt, isDriveInt, isLocalInt C.int
	if req.IsDir {
		isDirInt = 1
	}
	if req.IsDrive {
		isDriveInt = 1
	}
	if req.IsLocal {
		isLocalInt = 1
	}

	var outBuf *C.uint8_t
	var outLen C.int

	c.extractMu.Lock()
	ok := C.ldq_extract_linux_file_icon_png(cPath, cExt, isDirInt, isDriveInt, isLocalInt, linuxIconSizePx, &outBuf, &outLen)
	c.extractMu.Unlock()

	if ok == 0 || outBuf == nil || outLen <= 0 {
		if outBuf != nil {
			C.free(unsafe.Pointer(outBuf))
		}
		return ""
	}
	defer C.free(unsafe.Pointer(outBuf))

	raw := C.GoBytes(unsafe.Pointer(outBuf), outLen)
	return linuxIconDataURL + base64.StdEncoding.EncodeToString(raw)
}

func (c *winShellIconCache) GetBatch(items []FileIconRequest) map[string]string {
	out := make(map[string]string, len(items))
	if c == nil || len(items) == 0 {
		return out
	}
	now := time.Now()
	seenKeys := make(map[string]struct{}, len(items))
	for _, item := range items {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			continue
		}
		if _, dup := seenKeys[key]; dup {
			continue
		}
		seenKeys[key] = struct{}{}

		cacheKey := resolveLinuxIconCacheKey(item)
		c.mu.RLock()
		cached, ok := c.entries[cacheKey]
		c.mu.RUnlock()
		if ok && now.Sub(cached.fetchedAt) < linuxIconTTL {
			if cached.dataURL != "" {
				out[key] = cached.dataURL
			}
			continue
		}

		dataURL := c.extractDataURL(item)
		if dataURL != "" {
			c.mu.Lock()
			c.entries[cacheKey] = cachedLinuxIconEntry{
				dataURL:   dataURL,
				fetchedAt: time.Now(),
			}
			c.mu.Unlock()
			out[key] = dataURL
		}
	}
	return out
}

func (a *App) ensureIconCache() *winShellIconCache {
	if a == nil {
		return nil
	}
	a.fileHelperMu.Lock()
	defer a.fileHelperMu.Unlock()
	if a.iconExtractor == nil {
		a.iconExtractor = newWinShellIconCache()
	}
	return a.iconExtractor
}

func (a *App) GetFileIcons(items []FileIconRequest) map[string]string {
	cache := a.ensureIconCache()
	if cache == nil {
		return map[string]string{}
	}
	return cache.GetBatch(items)
}

func (a *App) ClearFileIconCache() {
	if a == nil {
		return
	}
	a.fileHelperMu.Lock()
	extractor := a.iconExtractor
	a.fileHelperMu.Unlock()
	if extractor != nil {
		extractor.Clear()
	}
}
