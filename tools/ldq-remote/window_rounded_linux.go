//go:build linux

package main

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
#include <gdk/gdk.h>
#include <cairo.h>
#include <math.h>
#include <pthread.h>
#include <string.h>

static GtkWindow *g_ldq_hooked_window = NULL;

typedef struct {
    int valid;
    int width;
    int height;
    int maximized;
    int has_pos;
    int x;
    int y;
} LdqLinuxWindowGeom;

static pthread_mutex_t g_ldq_geom_mu = PTHREAD_MUTEX_INITIALIZER;
static LdqLinuxWindowGeom g_ldq_pending_geom = {0};
static int g_ldq_has_pending_geom = 0;
static int g_ldq_pending_has_saved = 0;
static int g_ldq_pending_apply_max = 0;
static int g_ldq_geom_restored = 0;
static int g_ldq_geom_pos_pending = 0;
static int g_ldq_geom_max_pending = 0;
static LdqLinuxWindowGeom g_ldq_last_geom = {0};

static int ldq_is_wayland_display(void) {
    GdkDisplay *disp = gdk_display_get_default();
    if (!disp) return 0;
    return g_strcmp0(G_OBJECT_TYPE_NAME(disp), "GdkWaylandDisplay") == 0;
}

static int ldq_clamp_pos_to_gdk_monitors(int saved_x, int saved_y, int win_w, int win_h, int *out_x, int *out_y) {
    GdkDisplay *disp = gdk_display_get_default();
    if (!disp) {
        *out_x = saved_x;
        *out_y = saved_y;
        return 0;
    }
    int n = gdk_display_get_n_monitors(disp);
    if (n <= 0) {
        *out_x = saved_x;
        *out_y = saved_y;
        return 0;
    }
    int w = win_w > 1 ? win_w : 1;
    int h = win_h > 1 ? win_h : 1;
    double cx = (double)saved_x + (double)w * 0.5;
    double cy = (double)saved_y + (double)h * 0.5;
    GdkRectangle best_work;
    memset(&best_work, 0, sizeof(best_work));
    int has_best = 0;
    double best_area = -1.0;
    double best_dist_sq = 1e30;
    for (int i = 0; i < n; ++i) {
        GdkMonitor *mon = gdk_display_get_monitor(disp, i);
        if (!mon) continue;
        GdkRectangle work;
        memset(&work, 0, sizeof(work));
        gdk_monitor_get_workarea(mon, &work);
        if (work.width <= 0 || work.height <= 0) {
            gdk_monitor_get_geometry(mon, &work);
        }
        if (work.width <= 0 || work.height <= 0) continue;
        int ix0 = saved_x > work.x ? saved_x : work.x;
        int iy0 = saved_y > work.y ? saved_y : work.y;
        int ix1 = (saved_x + w) < (work.x + work.width) ? (saved_x + w) : (work.x + work.width);
        int iy1 = (saved_y + h) < (work.y + work.height) ? (saved_y + h) : (work.y + work.height);
        double area = (double)(ix1 > ix0 ? ix1 - ix0 : 0) * (double)(iy1 > iy0 ? iy1 - iy0 : 0);
        double clx = cx < (double)work.x ? (double)work.x : (cx > (double)(work.x + work.width) ? (double)(work.x + work.width) : cx);
        double cly = cy < (double)work.y ? (double)work.y : (cy > (double)(work.y + work.height) ? (double)(work.y + work.height) : cy);
        double dx = cx - clx;
        double dy = cy - cly;
        double dist_sq = dx * dx + dy * dy;
        if (!has_best || area > best_area + 0.5 || (fabs(area - best_area) <= 0.5 && dist_sq < best_dist_sq)) {
            has_best = 1;
            best_area = area;
            best_dist_sq = dist_sq;
            best_work = work;
        }
    }
    if (!has_best) {
        *out_x = saved_x;
        *out_y = saved_y;
        return 0;
    }
    int max_x = best_work.x + best_work.width - w;
    if (max_x < best_work.x) max_x = best_work.x;
    int max_y = best_work.y + best_work.height - h;
    if (max_y < best_work.y) max_y = best_work.y;
    *out_x = saved_x < best_work.x ? best_work.x : (saved_x > max_x ? max_x : saved_x);
    *out_y = saved_y < best_work.y ? best_work.y : (saved_y > max_y ? max_y : saved_y);
    return 1;
}

static void ldq_record_gtk_window_geom(GtkWindow *win) {
    if (!win) return;
    if (g_ldq_has_pending_geom && !g_ldq_geom_restored) {
        return;
    }
    if (g_ldq_geom_pos_pending || g_ldq_geom_max_pending) {
        return;
    }
    GtkWidget *w = GTK_WIDGET(win);
    GdkWindow *gw = gtk_widget_get_window(w);
    GdkWindowState st = gw ? gdk_window_get_state(gw) : (GdkWindowState)0;
    const GdkWindowState non_normal =
        (GdkWindowState)(GDK_WINDOW_STATE_MAXIMIZED |
                         GDK_WINDOW_STATE_FULLSCREEN |
                         GDK_WINDOW_STATE_ICONIFIED |
                         GDK_WINDOW_STATE_TILED |
                         GDK_WINDOW_STATE_TOP_TILED |
                         GDK_WINDOW_STATE_BOTTOM_TILED |
                         GDK_WINDOW_STATE_LEFT_TILED |
                         GDK_WINDOW_STATE_RIGHT_TILED);
    int is_max = (st & GDK_WINDOW_STATE_MAXIMIZED) != 0;

    pthread_mutex_lock(&g_ldq_geom_mu);
    if (g_ldq_last_geom.valid) {
        g_ldq_last_geom.maximized = is_max;
    }
    if ((st & non_normal) == 0 && gtk_widget_get_mapped(w)) {
        int ww = 0, wh = 0;
        gtk_window_get_size(win, &ww, &wh);
        if (ww >= 840 && wh >= 560) {
            g_ldq_last_geom.valid = 1;
            g_ldq_last_geom.width = ww;
            g_ldq_last_geom.height = wh;
            g_ldq_last_geom.maximized = is_max;
        }
        if (!ldq_is_wayland_display()) {
            int wx = 0, wy = 0;
            gtk_window_get_position(win, &wx, &wy);
            g_ldq_last_geom.has_pos = 1;
            g_ldq_last_geom.x = wx;
            g_ldq_last_geom.y = wy;
        }
    }
    pthread_mutex_unlock(&g_ldq_geom_mu);
}

static void ldq_apply_pending_geom_on_main(GtkWindow *win) {
    if (!win) return;
    int do_init = 0;
    int has_saved = 0;
    int apply_max = 0;
    LdqLinuxWindowGeom geom;
    memset(&geom, 0, sizeof(geom));

    pthread_mutex_lock(&g_ldq_geom_mu);
    if (g_ldq_has_pending_geom && !g_ldq_geom_restored) {
        do_init = 1;
        has_saved = g_ldq_pending_has_saved;
        apply_max = g_ldq_pending_apply_max;
        geom = g_ldq_pending_geom;
        g_ldq_geom_restored = 1;
        g_ldq_has_pending_geom = 0;
        if (has_saved) {
            g_ldq_last_geom = geom;
            g_ldq_last_geom.valid = 1;
            if (!ldq_is_wayland_display() && geom.has_pos) {
                g_ldq_geom_pos_pending = 1;
            }
            if (apply_max && geom.maximized) {
                g_ldq_geom_max_pending = 1;
            }
        }
    }
    pthread_mutex_unlock(&g_ldq_geom_mu);

    if (do_init && has_saved && geom.width >= 840 && geom.height >= 560) {
        gtk_window_resize(win, geom.width, geom.height);
    }
    if (g_ldq_geom_pos_pending && !ldq_is_wayland_display()) {
        int tx = 0, ty = 0;
        int gw = 0, gh = 0;
        pthread_mutex_lock(&g_ldq_geom_mu);
        tx = g_ldq_last_geom.x;
        ty = g_ldq_last_geom.y;
        gw = g_ldq_last_geom.width >= 840 ? g_ldq_last_geom.width : 1020;
        gh = g_ldq_last_geom.height >= 560 ? g_ldq_last_geom.height : 680;
        pthread_mutex_unlock(&g_ldq_geom_mu);
        int cx = tx, cy = ty;
        ldq_clamp_pos_to_gdk_monitors(tx, ty, gw, gh, &cx, &cy);
        gtk_window_move(win, cx, cy);
        if (gtk_widget_get_mapped(GTK_WIDGET(win))) {
            pthread_mutex_lock(&g_ldq_geom_mu);
            g_ldq_last_geom.x = cx;
            g_ldq_last_geom.y = cy;
            g_ldq_last_geom.has_pos = 1;
            g_ldq_geom_pos_pending = 0;
            pthread_mutex_unlock(&g_ldq_geom_mu);
        }
    }
    if (g_ldq_geom_max_pending && gtk_widget_get_mapped(GTK_WIDGET(win))) {
        g_ldq_geom_max_pending = 0;
        gtk_window_maximize(win);
    }
}

static gboolean ldq_apply_geom_after_map_idle(gpointer data) {
    GtkWindow *win = GTK_WINDOW(data);
    if (win && win == g_ldq_hooked_window) {
        ldq_apply_pending_geom_on_main(win);
    }
    return G_SOURCE_REMOVE;
}

static gboolean ldq_on_window_map_event(GtkWidget *widget, GdkEvent *ev, gpointer data) {
    (void)ev;
    (void)data;
    if (GTK_IS_WINDOW(widget) && (g_ldq_geom_pos_pending || g_ldq_geom_max_pending || (g_ldq_has_pending_geom && !g_ldq_geom_restored))) {
        g_idle_add(ldq_apply_geom_after_map_idle, widget);
    }
    return FALSE;
}

static gboolean ldq_on_window_configure_event(GtkWidget *widget, GdkEventConfigure *ev, gpointer data) {
    (void)ev;
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        ldq_record_gtk_window_geom(GTK_WINDOW(widget));
    }
    return FALSE;
}

static gboolean ldq_on_window_delete_event(GtkWidget *widget, GdkEvent *ev, gpointer data) {
    (void)ev;
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        ldq_record_gtk_window_geom(GTK_WINDOW(widget));
    }
    return FALSE;
}

static gboolean g_ldq_css_installed = FALSE;
static GtkCssProvider *g_ldq_rounded_provider = NULL;
static GtkCssProvider *g_ldq_box_provider = NULL;
static GtkWidget *g_ldq_webview_box = NULL;
static GtkWidget *g_ldq_clipped_webview = NULL;
static int g_ldq_rounded_active = 0;
static int g_ldq_in_wv_draw = 0;
static int g_ldq_in_style_sync = 0;
static gboolean g_ldq_frameless_hook_installed = FALSE;
static void (*g_ldq_orig_window_realize)(GtkWidget *widget) = NULL;
static GtkCssProvider *g_ldq_frameless_provider = NULL;

static void ldq_install_frameless_css_once(GdkScreen *screen) {
    if (g_ldq_frameless_provider || !screen) return;
    static const char *kFramelessCss =
        "window.csd.ldq-frameless-csd,"
        "window.csd.ldq-frameless-csd:backdrop,"
        "window.csd.ldq-frameless-csd > box,"
        "window.csd.ldq-frameless-csd > box:backdrop,"
        "window.csd.ldq-frameless-csd #webview-box,"
        "window.csd.ldq-frameless-csd #webview-box:backdrop,"
        "window.csd.ldq-frameless-csd decoration,"
        "window.csd.ldq-frameless-csd decoration:backdrop {"
        "  background-color: transparent;"
        "  background-image: none;"
        "  box-shadow: none;"
        "  border: none;"
        "  margin: 0;"
        "  padding: 0;"
        "  border-radius: 10px;"
        "}"
        "window.csd.ldq-frameless-csd.maximized,"
        "window.csd.ldq-frameless-csd.maximized decoration,"
        "window.csd.ldq-frameless-csd.maximized decoration:backdrop,"
        "window.csd.ldq-frameless-csd.fullscreen,"
        "window.csd.ldq-frameless-csd.fullscreen decoration {"
        "  border-radius: 0;"
        "}";
    g_ldq_frameless_provider = gtk_css_provider_new();
    gtk_css_provider_load_from_data(g_ldq_frameless_provider, kFramelessCss, -1, NULL);
    gtk_style_context_add_provider_for_screen(
        screen,
        GTK_STYLE_PROVIDER(g_ldq_frameless_provider),
        GTK_STYLE_PROVIDER_PRIORITY_USER + 2);
}

// On Wayland compositors that default to Server-Side Decorations (e.g. KWin), GTK3 ignores
// gtk_window_set_decorated(FALSE) alone and still lets the compositor attach an SSD frame.
// Attaching a hidden zero-height titlebar before realize forces GTK3 into CSD mode so the
// compositor drops the outer titlebar while CSS strips GTK's own border/shadow (Plan A).
static void ldq_fix_window_geometry_hints(GtkWindow *win) {
    if (!win) return;
    // Wails v2.17.1 SetMinMaxSize() on Wayland computes decoratorWidth = alloc.w - win.w
    // before the window is allocated (e.g. 1 - 1020 = -1019), clamping GDK_HINT_MAX_SIZE
    // below min_width/min_height and breaking both drag-resize and maximize.
    GdkGeometry geom;
    memset(&geom, 0, sizeof(geom));
    geom.min_width = 840;
    geom.min_height = 560;
    gtk_window_set_geometry_hints(win, NULL, &geom, GDK_HINT_MIN_SIZE);
}

static gboolean ldq_fix_hints_timeout(gpointer data) {
    GtkWindow *win = GTK_WINDOW(data);
    if (win && win == g_ldq_hooked_window) {
        ldq_fix_window_geometry_hints(win);
    }
    return G_SOURCE_REMOVE;
}

static void ldq_gtk_window_realize_hook(GtkWidget *widget) {
    if (GTK_IS_WINDOW(widget)) {
        GtkWindow *win = GTK_WINDOW(widget);
        if (gtk_window_get_window_type(win) == GTK_WINDOW_TOPLEVEL &&
            !gtk_window_get_decorated(win) &&
            gtk_window_get_titlebar(win) == NULL) {
            GtkWidget *empty_tb = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
            gtk_widget_set_size_request(empty_tb, -1, 0);
            gtk_widget_set_no_show_all(empty_tb, TRUE);
            gtk_widget_hide(empty_tb);
            gtk_window_set_titlebar(win, empty_tb);
            gtk_window_set_decorated(win, TRUE);
            gtk_style_context_add_class(gtk_widget_get_style_context(widget), "ldq-frameless-csd");
            ldq_install_frameless_css_once(gtk_widget_get_screen(widget));
            ldq_fix_window_geometry_hints(win);
        }
    }
    if (g_ldq_orig_window_realize) {
        g_ldq_orig_window_realize(widget);
    }
}

static void ldq_install_csd_frameless_hook(void) {
    if (g_ldq_frameless_hook_installed) return;
    if (!gtk_init_check(NULL, NULL)) return;
    GtkWidgetClass *wcls = GTK_WIDGET_CLASS(g_type_class_ref(GTK_TYPE_WINDOW));
    if (wcls && wcls->realize) {
        g_ldq_orig_window_realize = wcls->realize;
        wcls->realize = ldq_gtk_window_realize_hook;
        g_ldq_frameless_hook_installed = TRUE;
    }
}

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

// Clear only the 4 tiny outer 10px corner wedges to alpha=0 after WebKit draws so stale opaque
// pixels can never linger outside the rounded border after unmaximize under Wayland/WebKitGTK.
static gboolean ldq_on_webview_draw_clear_corners(GtkWidget *w, cairo_t *cr, gpointer data) {
    (void)data;
    if (!g_ldq_rounded_active || !g_ldq_hooked_window) return FALSE;
    if (!gtk_style_context_has_class(gtk_widget_get_style_context(GTK_WIDGET(g_ldq_hooked_window)), "ldq-frameless-csd")) {
        return FALSE;
    }
    const double width = (double)gtk_widget_get_allocated_width(w);
    const double height = (double)gtk_widget_get_allocated_height(w);
    const double r = 10.0;
    if (width <= 24.0 || height <= 24.0) return FALSE;

    cairo_save(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_CLEAR);
    cairo_new_path(cr);
    // Top-left
    cairo_move_to(cr, 0.0, 0.0);
    cairo_line_to(cr, r, 0.0);
    cairo_arc_negative(cr, r, r, r, -G_PI_2, G_PI);
    cairo_close_path(cr);
    // Top-right
    cairo_move_to(cr, width, 0.0);
    cairo_line_to(cr, width, r);
    cairo_arc_negative(cr, width - r, r, r, 0.0, -G_PI_2);
    cairo_close_path(cr);
    // Bottom-right
    cairo_move_to(cr, width, height);
    cairo_line_to(cr, width - r, height);
    cairo_arc_negative(cr, width - r, height - r, r, G_PI_2, 0.0);
    cairo_close_path(cr);
    // Bottom-left
    cairo_move_to(cr, 0.0, height);
    cairo_line_to(cr, 0.0, height - r);
    cairo_arc_negative(cr, r, height - r, r, G_PI, G_PI_2);
    cairo_close_path(cr);
    cairo_fill(cr);
    cairo_restore(cr);
    return FALSE;
}

static gboolean ldq_redraw_after_state_timeout(gpointer data) {
    GtkWindow *win = GTK_WINDOW(data);
    if (win && win == g_ldq_hooked_window) {
        if (g_ldq_clipped_webview) gtk_widget_queue_draw(g_ldq_clipped_webview);
        gtk_widget_queue_draw(GTK_WIDGET(win));
    }
    return G_SOURCE_REMOVE;
}

// Render WebKitWebView into an offscreen Cairo group and composite it back through a
// bottom-rounded mask so WebKit cannot reset the clip or overwrite GTK3's CSD border/shadow.
static gboolean ldq_on_webview_draw_clip(GtkWidget *w, cairo_t *cr, gpointer data) {
    (void)data;
    if (!g_ldq_rounded_active || g_ldq_in_wv_draw) return FALSE;
    if (g_ldq_hooked_window &&
        gtk_style_context_has_class(gtk_widget_get_style_context(GTK_WIDGET(g_ldq_hooked_window)), "ldq-frameless-csd")) {
        // Frameless CSD mode renders crisp 4-corner rounding directly in transparent HTML/CSS.
        return FALSE;
    }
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
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        GtkWindow *win = GTK_WINDOW(widget);
        if (gtk_style_context_has_class(gtk_widget_get_style_context(widget), "ldq-frameless-csd")) {
            ldq_fix_window_geometry_hints(win);
        }
        ldq_apply_rounded_classes(win, ldq_is_window_rounded_state(win));
        if (ev && (ev->changed_mask & (GDK_WINDOW_STATE_MAXIMIZED | GDK_WINDOW_STATE_FULLSCREEN |
                                       GDK_WINDOW_STATE_TILED | GDK_WINDOW_STATE_TOP_TILED |
                                       GDK_WINDOW_STATE_BOTTOM_TILED | GDK_WINDOW_STATE_LEFT_TILED |
                                       GDK_WINDOW_STATE_RIGHT_TILED)) != 0) {
            if (g_ldq_clipped_webview) gtk_widget_queue_draw(g_ldq_clipped_webview);
            gtk_widget_queue_draw(widget);
            g_timeout_add(120, ldq_redraw_after_state_timeout, win);
        }
        ldq_record_gtk_window_geom(win);
    }
    return FALSE;
}

static gboolean ldq_on_window_composited_changed(GtkWidget *widget, gpointer data) {
    (void)data;
    if (GTK_IS_WINDOW(widget)) {
        GtkWindow *win = GTK_WINDOW(widget);
        if (gtk_style_context_has_class(gtk_widget_get_style_context(widget), "ldq-frameless-csd")) {
            ldq_fix_window_geometry_hints(win);
        }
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
                g_signal_connect_after(wv, "draw", G_CALLBACK(ldq_on_webview_draw_clear_corners), NULL);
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
        g_signal_connect(w, "configure-event", G_CALLBACK(ldq_on_window_configure_event), NULL);
        g_signal_connect(w, "map-event", G_CALLBACK(ldq_on_window_map_event), NULL);
        g_signal_connect(w, "delete-event", G_CALLBACK(ldq_on_window_delete_event), NULL);
    }
    ldq_apply_pending_geom_on_main(target);
    if (gtk_style_context_has_class(gtk_widget_get_style_context(w), "ldq-frameless-csd")) {
        ldq_fix_window_geometry_hints(target);
        g_timeout_add(300, ldq_fix_hints_timeout, target);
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

static void ldq_schedule_restore_geom(const char *title, LdqLinuxWindowGeom geom, int has_saved, int apply_max) {
    pthread_mutex_lock(&g_ldq_geom_mu);
    if (!g_ldq_geom_restored) {
        g_ldq_pending_geom = geom;
        g_ldq_pending_has_saved = has_saved;
        g_ldq_pending_apply_max = apply_max;
        g_ldq_has_pending_geom = 1;
    }
    pthread_mutex_unlock(&g_ldq_geom_mu);
    ldq_request_sync_rounded_corners(title);
}

static int ldq_get_cached_window_geom(LdqLinuxWindowGeom *out_geom) {
    if (!out_geom) return 0;
    pthread_mutex_lock(&g_ldq_geom_mu);
    *out_geom = g_ldq_last_geom;
    int ok = g_ldq_last_geom.valid;
    pthread_mutex_unlock(&g_ldq_geom_mu);
    return ok;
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

func installLinuxFramelessCsdHook() {
	C.ldq_install_csd_frameless_hook()
}

func syncLinuxWindowRoundedCorners() {
	C.ldq_request_sync_rounded_corners(linuxMainWindowTitle)
}

func applyOwnMainWindowGeometry(_ string, saved windowGeometry, hasSaved bool, applyMaximize bool) bool {
	var cGeom C.LdqLinuxWindowGeom
	if hasSaved {
		cGeom.valid = 1
		cGeom.width = C.int(saved.Width)
		cGeom.height = C.int(saved.Height)
		if saved.Maximized {
			cGeom.maximized = 1
		}
		if saved.HasPos {
			cGeom.has_pos = 1
			cGeom.x = C.int(saved.X)
			cGeom.y = C.int(saved.Y)
		}
	}
	hs := C.int(0)
	if hasSaved {
		hs = 1
	}
	am := C.int(0)
	if applyMaximize {
		am = 1
	}
	C.ldq_schedule_restore_geom(linuxMainWindowTitle, cGeom, hs, am)
	return true
}

func captureOwnMainWindowGeometry(_ string) (windowGeometry, bool) {
	var cGeom C.LdqLinuxWindowGeom
	if C.ldq_get_cached_window_geom(&cGeom) == 0 || cGeom.valid == 0 {
		return windowGeometry{}, false
	}
	return normalizeWindowGeometry(windowGeometry{
		Width:     int(cGeom.width),
		Height:    int(cGeom.height),
		Maximized: cGeom.maximized != 0,
		HasPos:    cGeom.has_pos != 0,
		X:         int(cGeom.x),
		Y:         int(cGeom.y),
	})
}
