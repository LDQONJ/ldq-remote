//go:build linux

package main

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
#include <gdk/gdk.h>
#include <cairo.h>
#include <string.h>

static gboolean g_ldq_css_installed = FALSE;
static GtkCssProvider *g_ldq_rounded_provider = NULL;
static GtkCssProvider *g_ldq_box_provider = NULL;
static GtkWindow *g_ldq_hooked_window = NULL;
static GtkWidget *g_ldq_webview_box = NULL;
static GtkWidget *g_ldq_clipped_webview = NULL;
static int g_ldq_rounded_active = 0;
static int g_ldq_in_wv_draw = 0;
static int g_ldq_in_style_sync = 0;

static GtkWidget *ldq_find_widget_by_name(GtkWidget *root, const char *name) {
    if (!root || !name) return NULL;
    const char *wname = gtk_widget_get_name(root);
    if (wname && strcmp(wname, name) == 0) {
        return root;
    }
    if (GTK_IS_CONTAINER(root)) {
        GList *children = gtk_container_get_children(GTK_CONTAINER(root));
        GtkWidget *found = NULL;
        for (GList *it = children; it != NULL; it = it->next) {
            found = ldq_find_widget_by_name(GTK_WIDGET(it->data), name);
            if (found) break;
        }
        if (children) g_list_free(children);
        return found;
    }
    return NULL;
}

static int ldq_is_window_rounded_state(GtkWindow *win) {
    if (!win) return 0;
    GtkWidget *w = GTK_WIDGET(win);
    // Only clip bottom corners when GTK is using Client-Side Decorations (.csd, e.g. GNOME Wayland).
    // Under Server-Side Decorations (e.g. KDE Plasma Breeze SSD / X11 WM), clipping the inner
    // WebKitWebView leaves a visible rectangular SSD frame corner outside the rounded clip.
    GtkStyleContext *wctx = gtk_widget_get_style_context(w);
    if (!wctx || !gtk_style_context_has_class(wctx, "csd")) {
        return 0;
    }
    GdkScreen *screen = gtk_widget_get_screen(w);
    if (!screen || !gdk_screen_is_composited(screen)) {
        return 0;
    }
    GdkVisual *visual = gtk_widget_get_visual(w);
    GdkVisual *rgba = gdk_screen_get_rgba_visual(screen);
    if (!visual || !rgba || visual != rgba) {
        return 0;
    }
    GdkWindow *gw = gtk_widget_get_window(w);
    if (gw) {
        GdkWindowState st = gdk_window_get_state(gw);
        const GdkWindowState flat_mask =
            GDK_WINDOW_STATE_MAXIMIZED |
            GDK_WINDOW_STATE_FULLSCREEN |
            GDK_WINDOW_STATE_TILED |
            GDK_WINDOW_STATE_TOP_TILED |
            GDK_WINDOW_STATE_BOTTOM_TILED |
            GDK_WINDOW_STATE_LEFT_TILED |
            GDK_WINDOW_STATE_RIGHT_TILED;
        if ((st & flat_mask) != 0) {
            return 0;
        }
    }
    return 1;
}

// Render WebKitWebView into an offscreen Cairo group and composite it back through a
// bottom-rounded mask so WebKit cannot reset the clip or overwrite GTK3's CSD border/shadow.
static gboolean ldq_on_webview_draw_clip(GtkWidget *w, cairo_t *cr, gpointer data) {
    (void)data;
    if (!g_ldq_rounded_active || g_ldq_in_wv_draw) return FALSE;
    const int width = gtk_widget_get_allocated_width(w);
    const int height = gtk_widget_get_allocated_height(w);
    const double r = 10.0;
    if (width <= 24 || height <= 24) return FALSE;

    GtkWidgetClass *klass = GTK_WIDGET_GET_CLASS(w);
    if (!klass || !klass->draw) return FALSE;

    cairo_push_group(cr);
    g_ldq_in_wv_draw = 1;
    klass->draw(w, cr);
    g_ldq_in_wv_draw = 0;
    cairo_pop_group_to_source(cr);

    cairo_save(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);
    cairo_new_path(cr);
    cairo_move_to(cr, 0.0, 0.0);
    cairo_line_to(cr, (double)width, 0.0);
    cairo_line_to(cr, (double)width, (double)height - r);
    cairo_arc(cr, (double)width - r, (double)height - r, r, 0.0, G_PI_2);
    cairo_line_to(cr, r, (double)height);
    cairo_arc(cr, r, (double)height - r, r, G_PI_2, G_PI);
    cairo_close_path(cr);
    cairo_fill(cr);
    cairo_restore(cr);
    return TRUE;
}

static void ldq_apply_rounded_classes(GtkWindow *win, int rounded) {
    if (g_ldq_in_style_sync) return;
    g_ldq_in_style_sync = 1;
    g_ldq_rounded_active = rounded;
    if (!win) {
        g_ldq_in_style_sync = 0;
        return;
    }
    GtkStyleContext *wctx = gtk_widget_get_style_context(GTK_WIDGET(win));
    if (rounded) {
        gtk_style_context_add_class(wctx, "ldq-rounded");
    } else {
        gtk_style_context_remove_class(wctx, "ldq-rounded");
    }
    if (g_ldq_webview_box) {
        GtkStyleContext *bctx = gtk_widget_get_style_context(g_ldq_webview_box);
        if (rounded) {
            gtk_style_context_add_class(bctx, "ldq-rounded-box");
        } else {
            gtk_style_context_remove_class(bctx, "ldq-rounded-box");
        }
    }
    g_ldq_in_style_sync = 0;
    gtk_widget_queue_draw(GTK_WIDGET(win));
}

static void ldq_on_window_style_updated(GtkWidget *widget, gpointer data) {
    (void)data;
    if (g_ldq_in_style_sync || !GTK_IS_WINDOW(widget)) return;
    GtkWindow *win = GTK_WINDOW(widget);
    int want = ldq_is_window_rounded_state(win);
    if (want != g_ldq_rounded_active) {
        ldq_apply_rounded_classes(win, want);
    }
}

static gboolean ldq_on_window_state_event(GtkWidget *widget, GdkEventWindowState *ev, gpointer data) {
    (void)ev;
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        GtkWindow *win = GTK_WINDOW(widget);
        ldq_apply_rounded_classes(win, ldq_is_window_rounded_state(win));
    }
    return FALSE;
}

static gboolean ldq_on_window_composited_changed(GtkWidget *widget, gpointer data) {
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        GtkWindow *win = GTK_WINDOW(widget);
        ldq_apply_rounded_classes(win, ldq_is_window_rounded_state(win));
    }
    return FALSE;
}

static void ldq_install_rounded_css_once(GdkScreen *screen) {
    if (g_ldq_css_installed || !screen) return;
    static const char *kScreenCss =
        "window.csd.ldq-rounded decoration,"
        "window.csd.ldq-rounded decoration:backdrop {"
        "  border-top-left-radius: 10px;"
        "  border-top-right-radius: 10px;"
        "  border-bottom-left-radius: 10px;"
        "  border-bottom-right-radius: 10px;"
        "}"
        "window.csd.ldq-rounded > headerbar.titlebar,"
        "window.csd.ldq-rounded > headerbar.titlebar:backdrop,"
        "window.csd.ldq-rounded > .titlebar,"
        "window.csd.ldq-rounded > .titlebar:backdrop {"
        "  border-top-left-radius: 10px;"
        "  border-top-right-radius: 10px;"
        "}"
        "window.background.csd.ldq-rounded,"
        "window.background.csd.ldq-rounded:backdrop,"
        "window.background.csd.ldq-rounded > box,"
        "window.background.csd.ldq-rounded > box:backdrop {"
        "  background-color: transparent;"
        "  background-image: none;"
        "}";
    g_ldq_rounded_provider = gtk_css_provider_new();
    gtk_css_provider_load_from_data(g_ldq_rounded_provider, kScreenCss, -1, NULL);
    gtk_style_context_add_provider_for_screen(
        screen,
        GTK_STYLE_PROVIDER(g_ldq_rounded_provider),
        GTK_STYLE_PROVIDER_PRIORITY_USER + 1);

    static const char *kBoxCss =
        "#webview-box.ldq-rounded-box,"
        "#webview-box.ldq-rounded-box:backdrop {"
        "  background-color: transparent;"
        "  background-image: none;"
        "}";
    g_ldq_box_provider = gtk_css_provider_new();
    gtk_css_provider_load_from_data(g_ldq_box_provider, kBoxCss, -1, NULL);
    g_ldq_css_installed = TRUE;
}

static gboolean ldq_sync_rounded_corners_idle(gpointer data) {
    const char *title = (const char *)data;
    GList *list = gtk_window_list_toplevels();
    GtkWindow *target = NULL;
    for (GList *it = list; it != NULL; it = it->next) {
        if (!GTK_IS_WINDOW(it->data)) continue;
        GtkWindow *win = GTK_WINDOW(it->data);
        if (gtk_window_get_window_type(win) != GTK_WINDOW_TOPLEVEL) continue;
        const char *wt = gtk_window_get_title(win);
        if (wt && title && strcmp(wt, title) == 0) {
            target = win;
            break;
        }
    }
    if (list) g_list_free(list);
    if (!target) {
        return G_SOURCE_REMOVE;
    }

    GtkWidget *w = GTK_WIDGET(target);
    GdkScreen *screen = gtk_widget_get_screen(w);
    if (screen && gdk_screen_is_composited(screen)) {
        ldq_install_rounded_css_once(screen);
    }

    GtkWidget *wb = ldq_find_widget_by_name(w, "webview-box");
    if (wb && wb != g_ldq_webview_box) {
        g_ldq_webview_box = wb;
        if (g_ldq_box_provider) {
            gtk_style_context_add_provider(
                gtk_widget_get_style_context(wb),
                GTK_STYLE_PROVIDER(g_ldq_box_provider),
                GTK_STYLE_PROVIDER_PRIORITY_USER + 1);
        }
    }

    if (g_ldq_webview_box && GTK_IS_CONTAINER(g_ldq_webview_box)) {
        GList *children = gtk_container_get_children(GTK_CONTAINER(g_ldq_webview_box));
        if (children && children->data) {
            GtkWidget *wv = GTK_WIDGET(children->data);
            if (wv != g_ldq_clipped_webview) {
                g_ldq_clipped_webview = wv;
                g_signal_connect(wv, "draw", G_CALLBACK(ldq_on_webview_draw_clip), NULL);
            }
        }
        if (children) g_list_free(children);
    }

    if (g_ldq_hooked_window != target) {
        g_ldq_hooked_window = target;
        gtk_window_set_default_icon_name("ldq-remote");
        g_signal_connect(w, "window-state-event", G_CALLBACK(ldq_on_window_state_event), NULL);
        g_signal_connect(w, "composited-changed", G_CALLBACK(ldq_on_window_composited_changed), NULL);
        g_signal_connect(w, "style-updated", G_CALLBACK(ldq_on_window_style_updated), NULL);
    }
    ldq_apply_rounded_classes(target, ldq_is_window_rounded_state(target));
    return G_SOURCE_REMOVE;
}

static void ldq_request_sync_rounded_corners(const char *title) {
    g_idle_add(ldq_sync_rounded_corners_idle, (gpointer)title);
}

static void ldq_set_app_identity(const char *app_name) {
    if (app_name && app_name[0] != '\0') {
        g_set_application_name(app_name);
    }
}
*/
import "C"

var (
	linuxMainWindowTitle = C.CString(mainWindowTitle)
	linuxAppDisplayName  = C.CString("LDQ远程")
)

func setLinuxAppIdentity() {
	C.ldq_set_app_identity(linuxAppDisplayName)
}

func syncLinuxWindowRoundedCorners() {
	C.ldq_request_sync_rounded_corners(linuxMainWindowTitle)
}
