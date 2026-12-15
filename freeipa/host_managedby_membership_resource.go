// This file was originally inspired by the module structure and design patterns
// used by HashiCorp projects, but all code in this file was written from scratch.
//
// Previously licensed under the MPL-2.0.
// This file is now relicensed under the GNU General Public License v3.0 only,
// as permitted by Section 1.10 of the MPL.
//
// SPDX-License-Identifier: GPL-3.0-only

package freeipa

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	ipa "github.com/infra-monkey/go-freeipa/freeipa"
	"golang.org/x/exp/slices"
)

var _ resource.Resource = &HostManagedbyMembershipResource{}
var _ resource.ResourceWithImportState = &HostManagedbyMembershipResource{}

func NewHostManagedbyMembershipResource() resource.Resource {
	return &HostManagedbyMembershipResource{}
}

// HostManagedbyMembershipResource manages the list of hosts that manage a given host
// (IPA's `managedby_host` / "Managed by" attribute of `host`).
type HostManagedbyMembershipResource struct {
	client *ipa.Client
}

type HostManagedbyMembershipResourceModel struct {
	Id         types.String `tfsdk:"id"`
	Host       types.String `tfsdk:"host"`
	Hosts      types.List   `tfsdk:"hosts"`
	Identifier types.String `tfsdk:"identifier"`
}

func (r *HostManagedbyMembershipResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_host_managedby_membership"
}

func (r *HostManagedbyMembershipResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "FreeIPA Host Managed-By membership resource.\nManages the hosts that manage a given host (IPA `Managed by`). " +
			"The managed host's implicit self-membership and other managers not listed here are left untouched.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "ID of the resource (`<host>/<identifier>`)",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"host": schema.StringAttribute{
				MarkdownDescription: "FQDN of the managed host",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"hosts": schema.ListAttribute{
				MarkdownDescription: "FQDNs of the hosts that manage `host`",
				Required:            true,
				ElementType:         types.StringType,
			},
			"identifier": schema.StringAttribute{
				MarkdownDescription: "Unique identifier to differentiate multiple managed-by membership resources on the same host",
				Optional:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
		},
	}
}

func (r *HostManagedbyMembershipResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	config, ok := req.ProviderData.(*freeipaProviderModel)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *freeipaProviderModel, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	p := &freeipaProvider{}
	client, err := p.NewFreeIPAClient(ctx, config)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Create FreeIPA API Client",
			"An unexpected error occurred when creating the FreeIPA API client. "+
				"If the error is not clear, please contact the provider developers.\n\n"+
				"FreeIPA Client Error: "+err.Error(),
		)
		return
	}

	r.client = client
}

func hostListToStrings(list types.List) ([]string, error) {
	var values []string
	for _, value := range list.Elements() {
		val, err := strconv.Unquote(value.String())
		if err != nil {
			return nil, fmt.Errorf("invalid host value %q: %w", value.String(), err)
		}
		values = append(values, val)
	}
	return values, nil
}

func (r *HostManagedbyMembershipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data HostManagedbyMembershipResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hosts, err := hostListToStrings(data.Hosts)
	if err != nil {
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error creating freeipa host managedby membership: %s", err))
		return
	}

	args := ipa.HostAddManagedbyArgs{
		Fqdn: data.Host.ValueString(),
	}
	optArgs := ipa.HostAddManagedbyOptionalArgs{
		Host: &hosts,
	}
	if len(hosts) > 0 {
		res, err := r.client.HostAddManagedby(&args, &optArgs)
		if err != nil {
			resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error creating freeipa host managedby membership: %s", err))
			return
		}
		tflog.Debug(ctx, fmt.Sprintf("[DEBUG] Added managedby hosts to %s: %v", data.Host.ValueString(), res))
	}

	data.Id = types.StringValue(fmt.Sprintf("%s/%s", data.Host.ValueString(), data.Identifier.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *HostManagedbyMembershipResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data HostManagedbyMembershipResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	all := true
	res, err := r.client.HostShow(
		&ipa.HostShowArgs{Fqdn: data.Host.ValueString()},
		&ipa.HostShowOptionalArgs{All: &all},
	)
	if err != nil {
		if strings.Contains(err.Error(), "NotFound") {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error reading freeipa host %s: %s", data.Host.ValueString(), err))
		return
	}

	var current []string
	if res.Result.ManagedbyHost != nil {
		current = *res.Result.ManagedbyHost
	}

	var stateHosts []string
	for _, value := range data.Hosts.Elements() {
		val, _ := strconv.Unquote(value.String())
		if isStringListContainsCaseInsensistive(&current, &val) {
			stateHosts = append(stateHosts, val)
		}
	}

	var d diag.Diagnostics
	data.Hosts, d = types.ListValueFrom(ctx, types.StringType, stateHosts)
	resp.Diagnostics.Append(d...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *HostManagedbyMembershipResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data, state HostManagedbyMembershipResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var planarr, statearr, added, removed []string
	for _, value := range state.Hosts.Elements() {
		val, _ := strconv.Unquote(value.String())
		statearr = append(statearr, val)
	}
	for _, value := range data.Hosts.Elements() {
		val, _ := strconv.Unquote(value.String())
		planarr = append(planarr, val)
		if !slices.Contains(statearr, val) {
			added = append(added, val)
		}
	}
	for _, value := range statearr {
		if !slices.Contains(planarr, value) {
			removed = append(removed, value)
		}
	}

	if len(added) > 0 {
		_, err := r.client.HostAddManagedby(
			&ipa.HostAddManagedbyArgs{Fqdn: data.Host.ValueString()},
			&ipa.HostAddManagedbyOptionalArgs{Host: &added},
		)
		if err != nil {
			resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error adding managedby hosts to %s: %s", data.Host.ValueString(), err))
			return
		}
	}
	if len(removed) > 0 {
		_, err := r.client.HostRemoveManagedby(
			&ipa.HostRemoveManagedbyArgs{Fqdn: data.Host.ValueString()},
			&ipa.HostRemoveManagedbyOptionalArgs{Host: &removed},
		)
		if err != nil {
			resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error removing managedby hosts from %s: %s", data.Host.ValueString(), err))
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *HostManagedbyMembershipResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data HostManagedbyMembershipResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var hosts []string
	for _, value := range data.Hosts.Elements() {
		val, _ := strconv.Unquote(value.String())
		hosts = append(hosts, val)
	}
	if len(hosts) == 0 {
		return
	}

	_, err := r.client.HostRemoveManagedby(
		&ipa.HostRemoveManagedbyArgs{Fqdn: data.Host.ValueString()},
		&ipa.HostRemoveManagedbyOptionalArgs{Host: &hosts},
	)
	if err != nil && !strings.Contains(err.Error(), "NotFound") {
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Error deleting freeipa host managedby membership: %s", err))
		return
	}
}

func (r *HostManagedbyMembershipResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) < 2 {
		resp.Diagnostics.AddError("Import Error", fmt.Sprintf("Expected import ID format `<host>/<identifier>`, got %q", req.ID))
		return
	}
	host := strings.Join(parts[:len(parts)-1], "/")
	identifier := parts[len(parts)-1]

	all := true
	res, err := r.client.HostShow(
		&ipa.HostShowArgs{Fqdn: host},
		&ipa.HostShowOptionalArgs{All: &all},
	)
	if err != nil {
		if strings.Contains(err.Error(), "NotFound") {
			resp.Diagnostics.AddError("Import Error", fmt.Sprintf("Host %q not found", host))
			return
		}
		resp.Diagnostics.AddError("Import Error", fmt.Sprintf("Error reading freeipa host %s: %s", host, err))
		return
	}

	var hosts []string
	if res.Result.ManagedbyHost != nil {
		for _, h := range *res.Result.ManagedbyHost {
			if !strings.EqualFold(h, host) {
				hosts = append(hosts, h)
			}
		}
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("host"), host)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("hosts"), hosts)...)
}
