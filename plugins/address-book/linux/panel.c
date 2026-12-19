#include "tr_book.h"
#include "tr_proc.h"
#include "tr_settings.h"
#include "panel/tr_panel_browser.h"
#include <gtk/gtk.h>
#include <limits.h>
#include <string.h>

/* Keep the Wayland host and the GTK window on separate event loops. */
void tr_book_launch(const char *name, const char *url) {
    const char *args[] = { "/proc/self/exe", "book", name, url, NULL };
    tr_proc_spawn_detached(args, NULL);
}

enum { STAR, NAME, FOLDER, STATUS, ADDRESS, URL, ID, COUNT };
static GtkWidget *window, *server, *secret, *query, *only_stars, *message, *tree, *add_btn;
static GtkListStore *rows;
static char *pending_name, *pending_url, *portal;
static bool busy, refilter;
static GtkWidget *favorite_btn, *connect_btn;

static const char *field(const tr_jv_t *row, const char *key) {
    return tr_jv_str(tr_jv_get(row,key), "");
}

static char *selected(int col) {
    GtkTreeIter iter;
    char *value = NULL;
    if (gtk_tree_selection_get_selected(gtk_tree_view_get_selection(GTK_TREE_VIEW(tree)),NULL,&iter))
        gtk_tree_model_get(GTK_TREE_MODEL(rows), &iter, col, &value, -1);
    return value;
}

static void show_rows(const char *data) {
    char *before = selected(ID);
    gtk_list_store_clear(rows);
    tr_jv_t *root = tr_json_parse(data, strlen(data));
    if (!root || !tr_jv_is_arr(tr_jv_get(root,"entries"))) {
        gtk_label_set_text(GTK_LABEL(message),"Sign in to load your address book");
        goto done;
    }
    g_free(portal);
    portal = g_strdup(field(root,"server"));
    const tr_jv_t *entries = tr_jv_get(root,"entries");
    bool offline = tr_jv_bool(tr_jv_get(root,"offline"),false);
    for (size_t i = 0; i < tr_jv_len(entries); i++) {
        const tr_jv_t *entry = tr_jv_at(entries,i);
        GtkTreeIter iter;
        gtk_list_store_insert_with_values(rows,&iter,-1,
            STAR,tr_jv_bool(tr_jv_get(entry,"favorite"),false) ? "★" : "",
            NAME,field(entry,"name"), FOLDER,field(entry,"folder"),
            STATUS,offline ? "unknown" : field(entry,"status"), ADDRESS,field(entry,"address"), URL,field(entry,"url"),
            ID,field(entry,"id"), -1);
        if (before && !strcmp(before,field(entry,"id")))
            gtk_tree_selection_select_iter(gtk_tree_view_get_selection(GTK_TREE_VIEW(tree)), &iter);
    }
    GDateTime *updated = g_date_time_new_from_unix_local(tr_jv_i64(tr_jv_get(root,"updated"),0));
    char *when = updated ? g_date_time_format(updated,"%x %X") : NULL;
    char *summary = g_strdup_printf("%s   ·   %zu computers   ·   Updated %s",
        offline ? "Offline, read only" : "Connected", tr_jv_len(entries), when ? when : "—");
    gtk_label_set_text(GTK_LABEL(message),summary);
    if (add_btn) gtk_widget_set_sensitive(add_btn,!offline);
    gtk_widget_set_sensitive(favorite_btn,!offline);
    gtk_widget_set_sensitive(connect_btn,!offline);
    g_free(summary);
    g_free(when);
    if (updated) g_date_time_unref(updated);
done:
    g_free(before);
    tr_json_free(root);
}

typedef struct {
    const char *op;
    char *a, *b, *search;
    bool favorites;
} job;

static void work(GTask *task, gpointer source, gpointer data, GCancellable *cancel) {
    (void)source; (void)cancel;
    job *j = data;
    char *value = NULL;
    if (j->a) {
        value = tr_book_call(j->op,j->a,j->b,NULL,NULL);
        if (j->b) explicit_bzero(j->b,strlen(j->b));
        if (!value || strcmp(value,"OK") || !strcmp(j->op,"logout")) goto done;
        free(value);
    }
    value = tr_book_call(!strcmp(j->op,"filter") || !strcmp(j->op,"favorite") ? "filter" : "list",
                         j->search,j->favorites ? "1" : "",NULL,NULL);
done:
    g_task_return_pointer(task, value, free);
}

static void run(const char *op);
static void complete(GObject *source, GAsyncResult *response, gpointer data) {
    (void)source;
    job *j = data;
    char *value = g_task_propagate_pointer(G_TASK(response),NULL);
    busy = false;
    gtk_widget_set_sensitive(window,true);
    if (!value || *value == '!' || !strcmp(j->op,"logout")) {
        gtk_list_store_clear(rows);
        g_clear_pointer(&portal,g_free);
        const char *why = "Plugin unavailable";
        if (value) {
            if (!strcmp(value, "!login_required")) why = "Enter the server address and password to sign in";
            else if (!strcmp(value, "!unauthorized")) why = "Check your server password or PIN";
            else if (!strcmp(value, "!unavailable")) why = "Server unavailable";
            else why = *value == '!' ? value + 1 : "Signed out";
        }
        gtk_label_set_text(GTK_LABEL(message),why);
        if (add_btn) gtk_widget_set_sensitive(add_btn,false);
        gtk_widget_set_sensitive(favorite_btn,false);
        gtk_widget_set_sensitive(connect_btn,false);
    } else {
        if (!strcmp(j->op,"add")) gtk_widget_hide(add_btn);
        show_rows(value);
        if (portal && !strcmp(j->op,"login"))
            gtk_entry_set_text(GTK_ENTRY(server),portal);
    }
    free(value);
    g_free(j->a); g_free(j->b); g_free(j->search); g_free(j);
    if (refilter) { refilter = false; run("filter"); }
}

static void run(const char *op) {
    if (busy) {
        if (!strcmp(op,"filter")) refilter = true;
        return;
    }
    if (portal && strcmp(portal,gtk_entry_get_text(GTK_ENTRY(server))) &&
        (!strcmp(op,"add") || !strcmp(op,"open") || !strcmp(op,"portal") || !strcmp(op,"favorite"))) {
        gtk_label_set_text(GTK_LABEL(message),"Sign in to the new server first");
        return;
    }
    if (!strcmp(op,"open") || !strcmp(op,"portal")) {
        char *url = !strcmp(op,"open") ? selected(URL) : g_strdup(portal);
        if (url && *url) tr_panel_launch_peer_url(url);
        g_free(url);
        return;
    }
    job *j = g_new0(job,1);
    j->op = op;
    if (!strcmp(op,"login")) {
        j->a = g_strdup(gtk_entry_get_text(GTK_ENTRY(server)));
        j->b = g_strdup(gtk_entry_get_text(GTK_ENTRY(secret)));
        gtk_entry_set_text(GTK_ENTRY(secret),"");
    } else if (!strcmp(op,"add")) {
        j->a = g_strdup(pending_name);
        j->b = g_strdup(pending_url);
    } else if (!strcmp(op,"favorite")) {
        j->a = selected(ID);
        if (!j->a) { g_free(j); return; }
    } else if (!strcmp(op,"logout")) j->a = g_strdup("");
    j->search = g_strdup(gtk_entry_get_text(GTK_ENTRY(query)));
    j->favorites = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(only_stars));
    busy = true;
    if (j->a) gtk_widget_set_sensitive(window,false);
    GTask *task = g_task_new(NULL,NULL,complete,j);
    g_task_set_task_data(task,j,NULL);
    g_task_run_in_thread(task,work);
    g_object_unref(task);
}

static gboolean periodic(gpointer unused) {
    (void)unused;
    if (portal) run("list");
    return G_SOURCE_CONTINUE;
}

static GtkWidget *button(GtkWidget *box, const char *label, const char *op) {
    GtkWidget *b = gtk_button_new_with_label(label);
    gtk_box_pack_start(GTK_BOX(box),b,false,false,0);
    g_signal_connect_swapped(b,"clicked",G_CALLBACK(run),(gpointer)op);
    return b;
}

static GtkWidget *entry(GtkWidget *box, const char *hint) {
    GtkWidget *e = gtk_entry_new();
    gtk_entry_set_placeholder_text(GTK_ENTRY(e),hint);
    gtk_box_pack_start(GTK_BOX(box),e,true,true,0);
    return e;
}

int tr_book_panel(int argc, char **argv) {
    char dir[PATH_MAX];
    if (!tr_settings_config_dir(dir, sizeof(dir)) ||
        strlen(dir) + sizeof("/address-book-panel") > sizeof(dir) ||
        !tr_book_load(strcat(dir,"/address-book-panel"))) {
        fprintf(stderr,"TailRemote address book plugin unavailable\n");
        return 1;
    }
    gtk_init(NULL,NULL);
    window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(window),"TailRemote · Address book");
    gtk_window_set_default_size(GTK_WINDOW(window),850,520);
    gtk_container_set_border_width(GTK_CONTAINER(window),16);
    g_signal_connect(window,"destroy",G_CALLBACK(gtk_main_quit),NULL);
    GtkWidget *layout = gtk_box_new(GTK_ORIENTATION_VERTICAL,10);
    gtk_container_add(GTK_CONTAINER(window),layout);
    GtkWidget *top = gtk_box_new(GTK_ORIENTATION_HORIZONTAL,8);
    gtk_box_pack_start(GTK_BOX(layout),top,false,false,0);
    server = entry(top,"https://book.example.ts.net");
    char *configured = tr_book_call("server",NULL,NULL,NULL,NULL);
    if (configured && *configured != '!') gtk_entry_set_text(GTK_ENTRY(server),configured);
    free(configured);
    secret = entry(top,"Server password or PIN");
    gtk_entry_set_visibility(GTK_ENTRY(secret),false);
    button(top,"Sign in","login");
    button(top,"Sign out","logout");
    GtkWidget *tools = gtk_box_new(GTK_ORIENTATION_HORIZONTAL,8);
    gtk_box_pack_start(GTK_BOX(layout),tools,false,false,0);
    query = entry(tools,"Find computers");
    only_stars = gtk_check_button_new_with_label("Favorites");
    gtk_box_pack_start(GTK_BOX(tools),only_stars,false,false,0);
    g_signal_connect_swapped(query,"changed",G_CALLBACK(run),"filter");
    g_signal_connect_swapped(only_stars,"toggled",G_CALLBACK(run),"filter");
    button(tools,"Refresh","list");
    button(tools,"Edit in portal","portal");
    if (argc == 4) {
        pending_name = argv[2]; pending_url = argv[3];
        char *text = g_strdup_printf("Add %s   ·   %s",pending_name,pending_url);
        add_btn = button(layout,text,"add");
        g_free(text);
    }
    rows = gtk_list_store_new(COUNT,G_TYPE_STRING,G_TYPE_STRING,G_TYPE_STRING,G_TYPE_STRING,G_TYPE_STRING,G_TYPE_STRING,G_TYPE_STRING);
    tree = gtk_tree_view_new_with_model(GTK_TREE_MODEL(rows));
    const char *titles[] = {"★","Computer","Folder","Status","Address"};
    for (int i=0; i<URL; i++) {
        GtkCellRenderer *cell = gtk_cell_renderer_text_new();
        GtkTreeViewColumn *col = gtk_tree_view_column_new_with_attributes(titles[i],cell,"text",i,NULL);
        gtk_tree_view_column_set_resizable(col,true);
        gtk_tree_view_column_set_sort_column_id(col,i);
        gtk_tree_view_append_column(GTK_TREE_VIEW(tree),col);
    }
    g_signal_connect_swapped(tree,"row-activated",G_CALLBACK(run),"open");
    GtkWidget *scroll = gtk_scrolled_window_new(NULL,NULL);
    gtk_container_add(GTK_CONTAINER(scroll),tree);
    gtk_box_pack_start(GTK_BOX(layout),scroll,true,true,0);
    GtkWidget *bottom = gtk_box_new(GTK_ORIENTATION_HORIZONTAL,8);
    gtk_box_pack_start(GTK_BOX(layout),bottom,false,false,0);
    message = gtk_label_new("Loading…");
    gtk_box_pack_start(GTK_BOX(bottom),message,true,true,0);
    favorite_btn = button(bottom,"★ Toggle favorite","favorite");
    connect_btn = button(bottom,"Connect","open");
    gtk_widget_show_all(window);
    run("list");
    g_timeout_add_seconds(10,periodic,NULL);
    gtk_main();
    return 0;
}
