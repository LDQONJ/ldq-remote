//go:build linux

package main

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
#include <gdk/gdk.h>
#include <gdk-pixbuf/gdk-pixbuf.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    int kind; // 0 = empty, 1 = uri-list payload, 2 = png bytes
    char *uri_text;
    unsigned char *png_data;
    size_t png_len;
    int done;
    pthread_mutex_t mu;
    pthread_cond_t cond;
} LdqLinuxClipReq;

static void ldq_read_clipboard_on_gtk_thread(LdqLinuxClipReq *req) {
    GtkClipboard *cb = gtk_clipboard_get(GDK_SELECTION_CLIPBOARD);
    if (!cb) {
        return;
    }

    GdkAtom *targets = NULL;
    gint n_targets = 0;
    if (!gtk_clipboard_wait_for_targets(cb, &targets, &n_targets) || n_targets <= 0) {
        g_free(targets);
        return;
    }

    GdkAtom atom_uri_list = gdk_atom_intern_static_string("text/uri-list");
    GdkAtom atom_gnome = gdk_atom_intern_static_string("x-special/gnome-copied-files");
    GdkAtom atom_png = gdk_atom_intern_static_string("image/png");
    GdkAtom atom_jpeg = gdk_atom_intern_static_string("image/jpeg");
    GdkAtom atom_bmp = gdk_atom_intern_static_string("image/bmp");
    GdkAtom atom_webp = gdk_atom_intern_static_string("image/webp");
    GdkAtom atom_tiff = gdk_atom_intern_static_string("image/tiff");

    int has_uri = 0, has_gnome = 0, has_png = 0, has_img = 0;
    for (gint i = 0; i < n_targets; i++) {
        GdkAtom a = targets[i];
        if (a == atom_uri_list) has_uri = 1;
        else if (a == atom_gnome) has_gnome = 1;
        else if (a == atom_png) { has_png = 1; has_img = 1; }
        else if (a == atom_jpeg || a == atom_bmp || a == atom_webp || a == atom_tiff) has_img = 1;
    }
    g_free(targets);

    if (!has_uri && !has_gnome && !has_img) {
        return;
    }

    // Priority 1: text/uri-list (Dolphin / Nautilus / Thunar copy; only accept file:// entries
    // so browser image copies carrying an https:// URI still fall through to image/png).
    if (has_uri) {
        gchar **uris = gtk_clipboard_wait_for_uris(cb);
        if (uris) {
            GString *joined = g_string_new("");
            int matched_file = 0;
            for (gint i = 0; uris[i] != NULL; i++) {
                if (g_ascii_strncasecmp(uris[i], "file://", 7) != 0) continue;
                if (matched_file > 0) g_string_append_c(joined, '\n');
                g_string_append(joined, uris[i]);
                matched_file++;
            }
            g_strfreev(uris);
            if (matched_file > 0 && joined->len > 0) {
                req->kind = 1;
                req->uri_text = strdup(joined->str);
                g_string_free(joined, TRUE);
                return;
            }
            g_string_free(joined, TRUE);
        }
    }

    // Fallback: x-special/gnome-copied-files
    if (has_gnome) {
        GtkSelectionData *sel = gtk_clipboard_wait_for_contents(cb, atom_gnome);
        if (sel) {
            const guchar *data = gtk_selection_data_get_data(sel);
            gint len = gtk_selection_data_get_length(sel);
            if (data && len > 0) {
                char *buf = (char *)malloc((size_t)len + 1);
                if (buf) {
                    memcpy(buf, data, (size_t)len);
                    buf[len] = '\0';
                    req->kind = 1;
                    req->uri_text = buf;
                    gtk_selection_data_free(sel);
                    return;
                }
            }
            gtk_selection_data_free(sel);
        }
    }

    // Priority 2: Direct image/png bytes (lossless, preserves alpha).
    if (has_png) {
        GtkSelectionData *sel = gtk_clipboard_wait_for_contents(cb, atom_png);
        if (sel) {
            const guchar *data = gtk_selection_data_get_data(sel);
            gint len = gtk_selection_data_get_length(sel);
            if (data && len > 8 && (size_t)len <= (128u * 1024u * 1024u) &&
                memcmp(data, "\x89PNG\r\n\x1a\n", 8) == 0) {
                unsigned char *buf = (unsigned char *)malloc((size_t)len);
                if (buf) {
                    memcpy(buf, data, (size_t)len);
                    req->kind = 2;
                    req->png_data = buf;
                    req->png_len = (size_t)len;
                    gtk_selection_data_free(sel);
                    return;
                }
            }
            gtk_selection_data_free(sel);
        }
    }

    // Priority 3: Any other image format decoded by GdkPixbuf and re-encoded as PNG.
    if (has_img) {
        GdkPixbuf *pix = gtk_clipboard_wait_for_image(cb);
        if (pix) {
            gchar *png_buf = NULL;
            gsize png_len = 0;
            if (gdk_pixbuf_save_to_buffer(pix, &png_buf, &png_len, "png", NULL, NULL) &&
                png_buf && png_len > 0 && png_len <= (128u * 1024u * 1024u)) {
                unsigned char *copy = (unsigned char *)malloc(png_len);
                if (copy) {
                    memcpy(copy, png_buf, png_len);
                    req->kind = 2;
                    req->png_data = copy;
                    req->png_len = png_len;
                }
            }
            g_free(png_buf);
            g_object_unref(pix);
        }
    }
}

static gboolean ldq_clipboard_idle_cb(gpointer data) {
    LdqLinuxClipReq *req = (LdqLinuxClipReq *)data;
    ldq_read_clipboard_on_gtk_thread(req);
    pthread_mutex_lock(&req->mu);
    req->done = 1;
    pthread_cond_signal(&req->cond);
    pthread_mutex_unlock(&req->mu);
    return G_SOURCE_REMOVE;
}

static LdqLinuxClipReq *ldq_read_clipboard_linux(void) {
    LdqLinuxClipReq *req = (LdqLinuxClipReq *)calloc(1, sizeof(LdqLinuxClipReq));
    if (!req) return NULL;
    pthread_mutex_init(&req->mu, NULL);
    pthread_cond_init(&req->cond, NULL);

    if (g_main_context_is_owner(g_main_context_default())) {
        ldq_read_clipboard_on_gtk_thread(req);
        req->done = 1;
        return req;
    }

    g_idle_add(ldq_clipboard_idle_cb, req);
    pthread_mutex_lock(&req->mu);
    while (!req->done) {
        pthread_cond_wait(&req->cond, &req->mu);
    }
    pthread_mutex_unlock(&req->mu);
    return req;
}

static void ldq_free_clipboard_linux(LdqLinuxClipReq *req) {
    if (!req) return;
    free(req->uri_text);
    free(req->png_data);
    pthread_cond_destroy(&req->cond);
    pthread_mutex_destroy(&req->mu);
    free(req);
}
*/
import "C"

import "unsafe"

func platformReadClipboardFilesOrImage() (ClipboardPasteResult, error) {
	req := C.ldq_read_clipboard_linux()
	if req == nil {
		return ClipboardPasteResult{}, nil
	}
	defer C.ldq_free_clipboard_linux(req)

	switch req.kind {
	case 1:
		if req.uri_text == nil {
			return ClipboardPasteResult{}, nil
		}
		raw := C.GoString(req.uri_text)
		existing := normalizeExistingClipboardPaths(parseURIListClipboardPayload(raw))
		if len(existing) == 0 {
			return ClipboardPasteResult{}, nil
		}
		return ClipboardPasteResult{
			Kind:  "files",
			Paths: existing,
		}, nil
	case 2:
		if req.png_data == nil || req.png_len == 0 {
			return ClipboardPasteResult{}, nil
		}
		raw := C.GoBytes(unsafe.Pointer(req.png_data), C.int(req.png_len))
		saved, err := saveClipboardImagePNG(raw)
		if err != nil {
			return ClipboardPasteResult{}, err
		}
		return ClipboardPasteResult{
			Kind:  "image",
			Paths: []string{saved},
		}, nil
	default:
		return ClipboardPasteResult{}, nil
	}
}
