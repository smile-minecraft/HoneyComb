package bot

import (
	"errors"
	"testing"
)

func TestParseDomain(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		want  Domain
		isErr bool
	}{
		{name: "work", raw: "work", want: DomainWork},
		{name: "trimmed and upper case", raw: "  LIFE ", want: DomainLife},
		{name: "study", raw: "Study", want: DomainStudy},
		{name: "empty", raw: "", isErr: true},
		{name: "unknown", raw: "hobby", isErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDomain(tc.raw)
			if tc.isErr {
				if !errors.Is(err, ErrInvalidDomain) {
					t.Fatalf("ParseDomain(%q) error = %v, want ErrInvalidDomain", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDomain(%q) error = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseDomain(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestDomainsListsTheThreeDomains(t *testing.T) {
	domains := Domains()
	if len(domains) != 3 {
		t.Fatalf("Domains() = %d entries, want 3", len(domains))
	}
	want := []Domain{DomainWork, DomainLife, DomainStudy}
	for i, domain := range domains {
		if domain != want[i] {
			t.Fatalf("Domains()[%d] = %q, want %q", i, domain, want[i])
		}
		if domain.Label() == "" {
			t.Fatalf("Domain(%q).Label() is empty", domain)
		}
	}
}

func TestChannelRefValidate(t *testing.T) {
	cases := []struct {
		name  string
		ref   ChannelRef
		isErr bool
	}{
		{
			name: "channel",
			ref:  ChannelRef{Domain: DomainWork, Kind: ChannelChannel, ID: "123"},
		},
		{
			name:  "missing id",
			ref:   ChannelRef{Domain: DomainWork, Kind: ChannelChannel},
			isErr: true,
		},
		{
			name:  "missing kind",
			ref:   ChannelRef{Domain: DomainWork, ID: "123"},
			isErr: true,
		},
		{
			name:  "bad domain",
			ref:   ChannelRef{Domain: "hobby", Kind: ChannelChannel, ID: "123"},
			isErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.ref.Validate()
			if tc.isErr && err == nil {
				t.Fatalf("Validate() = nil, want error")
			}
			if !tc.isErr && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestThreadSpecKeyAndName(t *testing.T) {
	spec := ThreadSpec{Domain: DomainWork, ProjectID: "proj-a", WorkID: "work-1"}
	if got, want := spec.Key(), "work|proj-a|work-1"; got != want {
		t.Fatalf("Key() = %q, want %q", got, want)
	}
	if got, want := spec.Name(), "work-1"; got != want {
		t.Fatalf("Name() = %q, want %q", got, want)
	}
	spec.Title = "Release train"
	if got, want := spec.Name(), "Release train"; got != want {
		t.Fatalf("Name() = %q, want %q", got, want)
	}
	if err := (ThreadSpec{Domain: DomainLife}).Validate(); err == nil {
		t.Fatal("Validate() = nil for a thread without any name, want error")
	}
}

func TestEncodeDecodeActionData(t *testing.T) {
	cases := []struct {
		kind   CardKind
		action Action
		cardID string
	}{
		{CardEscalation, ActionApprove, "card-1"},
		{CardEscalation, ActionRevise, "card-2"},
		{CardEscalation, ActionCancel, "card-3"},
		{CardPRApproval, ActionMerge, "pr-1"},
		{CardPRApproval, ActionReject, "pr-2"},
		{CardPRApproval, ActionOpenADE, "pr-3-colon:inner"},
	}
	for _, tc := range cases {
		encoded := EncodeActionData(tc.kind, tc.action, tc.cardID)
		kind, action, cardID, err := DecodeActionData(encoded)
		if err != nil {
			t.Fatalf("DecodeActionData(%q) error = %v", encoded, err)
		}
		if kind != tc.kind || action != tc.action || cardID != tc.cardID {
			t.Fatalf("DecodeActionData(%q) = (%q, %q, %q), want (%q, %q, %q)",
				encoded, kind, action, cardID, tc.kind, tc.action, tc.cardID)
		}
	}
}

func TestDecodeActionDataRejectsBadPayloads(t *testing.T) {
	cases := []struct {
		name   string
		data   string
		wantIs error
	}{
		{name: "empty", data: "", wantIs: ErrInvalidCallbackData},
		{name: "foreign prefix", data: "other:escalation:approve:card-1", wantIs: ErrInvalidCallbackData},
		{name: "too few segments", data: "hcb:escalation:approve", wantIs: ErrInvalidCallbackData},
		{name: "unknown kind", data: "hcb:deploy:approve:card-1", wantIs: ErrInvalidCallbackData},
		{name: "action of another card", data: "hcb:escalation:merge:card-1", wantIs: ErrUnknownAction},
		{name: "missing card id", data: "hcb:escalation:approve:   ", wantIs: ErrInvalidCallbackData},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := DecodeActionData(tc.data)
			if !errors.Is(err, tc.wantIs) {
				t.Fatalf("DecodeActionData(%q) error = %v, want %v", tc.data, err, tc.wantIs)
			}
		})
	}
}

func TestActionsOf(t *testing.T) {
	if got, want := joinActions(ActionsOf(CardEscalation)), "approve,revise,cancel"; got != want {
		t.Fatalf("escalation actions = %q, want %q", got, want)
	}
	if got, want := joinActions(ActionsOf(CardPRApproval)), "merge,reject,open_ade"; got != want {
		t.Fatalf("pull request actions = %q, want %q", got, want)
	}
	if got := ActionsOf(CardKind("unknown")); got != nil {
		t.Fatalf("unknown card actions = %v, want nil", got)
	}
}

func TestPRApprovalCardValidate(t *testing.T) {
	valid := PRApprovalCard{CardID: "pr-1", Domain: DomainWork, Title: "Merge the fix"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	if err := (PRApprovalCard{Domain: DomainWork, Title: "x"}).Validate(); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("Validate() without card id = %v, want ErrInvalidCard", err)
	}
	if err := (PRApprovalCard{CardID: "pr-2", Domain: "hobby", Title: "x"}).Validate(); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("Validate() with bad domain = %v, want ErrInvalidDomain", err)
	}
	if err := (PRApprovalCard{CardID: "pr-3", Domain: DomainLife}).Validate(); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("Validate() without title = %v, want ErrInvalidCard", err)
	}
}
