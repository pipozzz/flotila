package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Database user made by hand: a named postgres/mysql/mariadb user with a
// role. The password exists only in the create and rotate answers, so it
// lives in the state (sensitive); changing rotate_when rotates it, every
// other attribute replaces the user.
type databaseUserResource struct{ c *client }

func newDatabaseUserResource() resource.Resource { return &databaseUserResource{} }

type databaseUserModel struct {
	ID           types.String `tfsdk:"id"`
	Database     types.String `tfsdk:"database"`
	Name         types.String `tfsdk:"name"`
	Role         types.String `tfsdk:"role"`
	Schema       types.String `tfsdk:"schema"`
	RotateWithDB types.Bool   `tfsdk:"rotate_with_db"`
	RotateWhen   types.String `tfsdk:"rotate_when"`
	Password     types.String `tfsdk:"password"`
	URL          types.String `tfsdk:"url"`
}

type apiDatabaseUser struct {
	User         string `json:"user"`
	Role         string `json:"role"`
	Schema       string `json:"schema"`
	Manual       bool   `json:"manual"`
	RotateWithDB bool   `json:"rotate_with_db"`
}

type apiDatabaseUserSecret struct {
	User       apiDatabaseUser   `json:"user"`
	Password   string            `json:"password"`
	Connection map[string]string `json:"connection"`
}

func (r *databaseUserResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database_user"
}

func (r *databaseUserResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "A database user made by hand on a postgres, mysql or mariadb database, for a tool or a person that is not an app of the cluster (apps get theirs from a link's role). Its rights are a link role's: readonly, readwrite or owner (one owner per database), granted again on every sync so new tables are covered. Needs the admin role in the database's project. The password is known only at creation and rotation: an imported user has none until rotate_when changes. Deleting drops the user and ends its sessions.",
		Attributes: map[string]schema.Attribute{
			"id":       schema.StringAttribute{Computed: true, PlanModifiers: keep, Description: "database/name"},
			"database": schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "The database's ID (project--environment--name)."},
			"name":     schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "The user's name: a lowercase letter, then lowercase letters, digits or _ (at most 31). Not app, root, postgres, flotila_*, tmp_*, pg_* or a link user's u_<app>_<hash>."},
			"role": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("readonly"), PlanModifiers: replace,
				Description: "readonly (SELECT), readwrite (rows) or owner (the schema; one per database, links included). Default readonly."},
			"schema": schema.StringAttribute{Optional: true, PlanModifiers: replace,
				Description: "Postgres: limit the user to this schema (made when missing, owned by the shared user). Default public; not with owner."},
			"rotate_with_db": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
				Description:   "The database's password rotation gives this user a new password too (the state then holds a stale one until rotate_when changes)."},
			"rotate_when": schema.StringAttribute{Optional: true,
				Description: "Any value; changing it rotates the password (for example a date, or time_rotating's id)."},
			"password": schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep, Description: "The user's password (from creation or the last rotation)."},
			"url":      schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep, Description: "A connection URL inside the cluster with the user and its password."},
		},
	}
}

func (r *databaseUserResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func dbUsersPath(db string) string { return "/api/dbs/" + url.PathEscape(db) + "/users" }

func (r *databaseUserResource) read(ctx context.Context, m *databaseUserModel) error {
	db, name, ok := strings.Cut(m.ID.ValueString(), "/")
	if !ok {
		return fmt.Errorf("database user ID %q: want database/name", m.ID.ValueString())
	}
	var out struct {
		Users []apiDatabaseUser `json:"users"`
	}
	if err := r.c.do(ctx, "GET", dbUsersPath(db), nil, &out); err != nil {
		return err
	}
	for _, u := range out.Users {
		if u.User == name && u.Manual {
			m.Database, m.Name, m.Role = types.StringValue(db), types.StringValue(u.User), types.StringValue(u.Role)
			m.RotateWithDB = types.BoolValue(u.RotateWithDB)
			if u.Schema != "" || !m.Schema.IsNull() && m.Schema.ValueString() != "public" {
				m.Schema = types.StringValue(u.Schema)
			}
			return nil
		}
	}
	return errNotFound
}

func (m *databaseUserModel) setSecret(s apiDatabaseUserSecret) {
	m.Password = types.StringValue(s.Password)
	m.URL = types.StringValue(s.Connection["url"])
}

func (r *databaseUserResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m databaseUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"user": m.Name.ValueString(), "role": m.Role.ValueString(), "rotate_with_db": m.RotateWithDB.ValueBool()}
	if s := m.Schema.ValueString(); s != "" {
		body["schema"] = s
	}
	var out apiDatabaseUserSecret
	if err := r.c.do(ctx, "POST", dbUsersPath(m.Database.ValueString()), body, &out); err != nil {
		resp.Diagnostics.AddError("create database user", err.Error())
		return
	}
	m.ID = types.StringValue(m.Database.ValueString() + "/" + out.User.User)
	m.setSecret(out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *databaseUserResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m databaseUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read database user", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update runs only for rotate_when (everything else replaces the user):
// a new password.
func (r *databaseUserResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, prior databaseUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.Password, m.URL = prior.Password, prior.URL
	if !m.RotateWhen.Equal(prior.RotateWhen) {
		var out apiDatabaseUserSecret
		if err := r.c.do(ctx, "POST", dbUsersPath(m.Database.ValueString())+"/"+url.PathEscape(m.Name.ValueString())+"/rotate", nil, &out); err != nil {
			resp.Diagnostics.AddError("rotate database user", err.Error())
			return
		}
		m.setSecret(out)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *databaseUserResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m databaseUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.do(ctx, "DELETE", dbUsersPath(m.Database.ValueString())+"/"+url.PathEscape(m.Name.ValueString()), nil, nil)
	if err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete database user", err.Error())
	}
}

// ImportState takes database/name (the password stays unknown until
// rotate_when changes).
func (r *databaseUserResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	m := databaseUserModel{ID: types.StringValue(req.ID), Schema: types.StringNull(), RotateWhen: types.StringNull(), Password: types.StringNull(), URL: types.StringNull()}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import database user", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
