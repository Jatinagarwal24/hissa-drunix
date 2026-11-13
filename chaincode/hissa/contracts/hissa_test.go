package contracts

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	nbfc   = "NbfcMSP"   // originating RE
	bank   = "BankMSP"   // partner RE
	escrow = "EscrowMSP" // escrow bank
	bank2  = "Bank2MSP"  // TLE buyer
)

// newTestLedger registers a standard CLA and returns a context acting as the
// NBFC. CLA: 20% NBFC share, 18% annual rate, 10% servicing fee on interest,
// 5% DLG cap.
func newTestLedger(t *testing.T) *mockContext {
	t.Helper()
	ctx := &mockContext{stub: newMockStub(), msp: nbfc}
	ctx.stub.transient["terms"] = []byte(`{"originatorYield":"19.5%","partnerYield":"16.2%","notes":"demo CLA"}`)
	cla := &CLAContract{}
	if err := cla.RegisterCLA(ctx, "CLA-001", nbfc, bank, escrow, 2000, 1800, 1000, 500, "ESC-ACC-42"); err != nil {
		t.Fatalf("RegisterCLA: %v", err)
	}
	return ctx
}

// disburseDemoLoan mints the Rs 5,00,000 demo loan with a Rs 12,700 EMI.
func disburseDemoLoan(t *testing.T, ctx *mockContext) {
	t.Helper()
	token := &TokenContract{}
	if err := token.Disburse(ctx.as(nbfc), "LOAN-H1", "CLA-001", 50_000_000, 1_270_000, "2026-12-01"); err != nil {
		t.Fatalf("Disburse: %v", err)
	}
}

func TestFullDemoFlow(t *testing.T) {
	ctx := newTestLedger(t)
	token := &TokenContract{}
	esc := &EscrowContract{}
	settle := &SettlementContract{}
	class := &ClassificationContract{}
	tle := &TLEContract{}
	dlg := &DLGContract{}

	// Private terms are visible to the lenders, anchored by hash on-channel.
	claC := &CLAContract{}
	storedCLA, err := claC.GetCLA(ctx, "CLA-001")
	if err != nil {
		t.Fatalf("GetCLA: %v", err)
	}
	if storedCLA.TermsHash == "" {
		t.Fatal("expected private terms hash to be anchored on the CLA")
	}
	terms, err := claC.GetPrivateTerms(ctx.as(bank), "CLA-001")
	if err != nil {
		t.Fatalf("GetPrivateTerms as partner: %v", err)
	}
	if terms.OriginatorYield != "19.5%" {
		t.Fatalf("unexpected private terms: %+v", terms)
	}

	// Disburse: 500,000 units minted 80:20 to bank:nbfc.
	disburseDemoLoan(t, ctx)
	nbfcUnits, _ := token.BalanceOf(ctx, "LOAN-H1", nbfc)
	bankUnits, _ := token.BalanceOf(ctx, "LOAN-H1", bank)
	if nbfcUnits != 100_000 || bankUnits != 400_000 {
		t.Fatalf("unexpected unit split: nbfc=%d bank=%d", nbfcUnits, bankUnits)
	}

	// EMI 1 arrives into escrow and settles.
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-001", 1_270_000, "NACH"); err != nil {
		t.Fatalf("CreditCollection: %v", err)
	}
	st, err := settle.ExecuteSettlement(ctx.as(escrow), "LOAN-H1", "UTR-001")
	if err != nil {
		t.Fatalf("ExecuteSettlement: %v", err)
	}
	// interestDue = 50,000,000 * 1800 / 120,000 = 750,000; fee = 75,000.
	if st.FeePaise != 75_000 || st.InterestPaise != 675_000 || st.PrincipalPaise != 520_000 {
		t.Fatalf("unexpected waterfall: %+v", st)
	}
	if st.OutstandingAfter != 49_480_000 {
		t.Fatalf("unexpected outstanding: %d", st.OutstandingAfter)
	}
	var nbfcAlloc, bankAlloc *Allocation
	for i := range st.Allocations {
		switch st.Allocations[i].MSP {
		case nbfc:
			nbfcAlloc = &st.Allocations[i]
		case bank:
			bankAlloc = &st.Allocations[i]
		}
	}
	// NBFC: fee 75,000 + 20% of interest 135,000 + 20% of principal 104,000.
	if nbfcAlloc == nil || nbfcAlloc.TotalPaise != 314_000 {
		t.Fatalf("unexpected NBFC allocation: %+v", nbfcAlloc)
	}
	if bankAlloc == nil || bankAlloc.TotalPaise != 956_000 {
		t.Fatalf("unexpected bank allocation: %+v", bankAlloc)
	}
	if nbfcAlloc.TotalPaise+bankAlloc.TotalPaise != 1_270_000 {
		t.Fatal("settlement does not conserve money")
	}

	// RTGS netting accumulated for the value date.
	net, err := settle.GetRTGSNet(ctx, "2026-11-15", bank)
	if err != nil || net.AmountPaise != 956_000 {
		t.Fatalf("unexpected RTGS net for bank: %+v err=%v", net, err)
	}

	// Classification: bank reports DPD 35, worst-of makes SMA-1 effective for
	// both books even though the NBFC still reports current.
	if _, err := class.ReportDPD(ctx.as(bank), "LOAN-H1", 35, "2026-12-15"); err != nil {
		t.Fatalf("ReportDPD bank: %v", err)
	}
	cls, _ := class.GetClassification(ctx, "LOAN-H1")
	if cls.Effective != "SMA-1" {
		t.Fatalf("expected SMA-1, got %s", cls.Effective)
	}
	if _, err := class.ReportDPD(ctx.as(nbfc), "LOAN-H1", 0, "2026-12-15"); err != nil {
		t.Fatalf("ReportDPD nbfc: %v", err)
	}
	cls, _ = class.GetClassification(ctx, "LOAN-H1")
	if cls.Effective != "SMA-1" {
		t.Fatalf("worst-of rule broken: got %s", cls.Effective)
	}

	// Cure: both lenders report current again, classification downgrades.
	if _, err := class.ReportDPD(ctx.as(bank), "LOAN-H1", 0, "2026-12-20"); err != nil {
		t.Fatalf("ReportDPD cure: %v", err)
	}
	cls, _ = class.GetClassification(ctx, "LOAN-H1")
	if cls.Effective != "STANDARD" {
		t.Fatalf("cure did not downgrade: got %s", cls.Effective)
	}

	// TLE: bank sells 30% of the loan (150,000 units) to a second bank.
	if err := tle.ProposeTransfer(ctx.as(bank), "TLE-001", "LOAN-H1", bank2, 150_000, 14_500_000); err != nil {
		t.Fatalf("ProposeTransfer: %v", err)
	}
	if err := tle.ConsentTransfer(ctx.as(nbfc), "TLE-001"); err != nil {
		t.Fatalf("ConsentTransfer: %v", err)
	}
	if err := tle.AcceptTransfer(ctx.as(bank2), "TLE-001"); err != nil {
		t.Fatalf("AcceptTransfer: %v", err)
	}
	holders, err := token.Holders(ctx, "LOAN-H1")
	if err != nil || len(holders) != 3 {
		t.Fatalf("expected 3 holders, got %v err=%v", holders, err)
	}

	// EMI 2 now splits three ways, pro rata to current holders.
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-002", 1_270_000, "UPI-AUTOPAY"); err != nil {
		t.Fatalf("CreditCollection 2: %v", err)
	}
	st2, err := settle.ExecuteSettlement(ctx.as(bank), "LOAN-H1", "UTR-002")
	if err != nil {
		t.Fatalf("ExecuteSettlement 2: %v", err)
	}
	if len(st2.Allocations) != 3 {
		t.Fatalf("expected 3 allocations, got %d", len(st2.Allocations))
	}
	var total int64
	for _, a := range st2.Allocations {
		total += a.TotalPaise
	}
	if total != 1_270_000 {
		t.Fatalf("three-way settlement does not conserve money: %d", total)
	}

	// NPA and DLG: bank reports DPD 95, loan goes NPA, bank draws the DLG.
	if _, err := class.ReportDPD(ctx.as(bank), "LOAN-H1", 95, "2027-03-15"); err != nil {
		t.Fatalf("ReportDPD NPA: %v", err)
	}
	if err := dlg.RegisterDLG(ctx.as(nbfc), "CLA-001", "FD-REF-9"); err != nil {
		t.Fatalf("RegisterDLG: %v", err)
	}
	// Cap = 5% of 50,000,000 disbursed = 2,500,000 paise.
	if _, err := dlg.InvokeDLG(ctx.as(bank), "CLA-001", "LOAN-H1", 2_000_000); err != nil {
		t.Fatalf("InvokeDLG: %v", err)
	}
	if _, err := dlg.InvokeDLG(ctx.as(bank), "CLA-001", "LOAN-H1", 1_000_000); err == nil {
		t.Fatal("expected DLG cap breach to be rejected")
	}

	// Events were emitted along the way.
	for _, ev := range []string{"CLARegistered", "LoanDisbursed", "CollectionReceived", "SettlementExecuted", "ClassificationChanged", "TransferExecuted", "DLGInvoked"} {
		if _, ok := ctx.stub.events[ev]; !ok {
			t.Errorf("expected event %s to be emitted", ev)
		}
	}
}

func TestRetentionFloorOnCLA(t *testing.T) {
	ctx := &mockContext{stub: newMockStub(), msp: nbfc}
	cla := &CLAContract{}
	if err := cla.RegisterCLA(ctx, "CLA-BAD", nbfc, bank, escrow, 500, 1800, 1000, 0, "ESC"); err == nil {
		t.Fatal("expected a 5% originator share to be rejected")
	}
	if err := cla.RegisterCLA(ctx, "CLA-BAD2", nbfc, bank, escrow, 9500, 1800, 1000, 0, "ESC"); err == nil {
		t.Fatal("expected a 95% originator share to be rejected")
	}
}

func TestRetentionFloorOnTransfer(t *testing.T) {
	ctx := newTestLedger(t)
	disburseDemoLoan(t, ctx)
	tle := &TLEContract{}
	// NBFC holds 100,000 units; floor is 50,000. Selling 60,000 breaches it.
	err := tle.ProposeTransfer(ctx.as(nbfc), "TLE-X", "LOAN-H1", bank2, 60_000, 0)
	if err == nil || !strings.Contains(err.Error(), "retention floor") {
		t.Fatalf("expected retention floor rejection, got %v", err)
	}
	// Selling 50,000 keeps exactly 10% and is allowed.
	if err := tle.ProposeTransfer(ctx.as(nbfc), "TLE-Y", "LOAN-H1", bank2, 50_000, 0); err != nil {
		t.Fatalf("expected transfer at the floor to be allowed: %v", err)
	}
}

func TestDuplicateUTRIsRejected(t *testing.T) {
	ctx := newTestLedger(t)
	disburseDemoLoan(t, ctx)
	esc := &EscrowContract{}
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-DUP", 1_270_000, "NACH"); err != nil {
		t.Fatalf("first credit: %v", err)
	}
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-DUP", 1_270_000, "NACH"); err == nil {
		t.Fatal("expected a replayed UTR to be rejected")
	}
	acct, _ := esc.GetEscrow(ctx, "LOAN-H1")
	if acct.BalancePaise != 1_270_000 {
		t.Fatalf("replay changed the escrow balance: %d", acct.BalancePaise)
	}
}

func TestDoubleSettlementIsRejected(t *testing.T) {
	ctx := newTestLedger(t)
	disburseDemoLoan(t, ctx)
	esc := &EscrowContract{}
	settle := &SettlementContract{}
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-1", 1_270_000, "NACH"); err != nil {
		t.Fatal(err)
	}
	if _, err := settle.ExecuteSettlement(ctx.as(escrow), "LOAN-H1", "UTR-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := settle.ExecuteSettlement(ctx.as(escrow), "LOAN-H1", "UTR-1"); err == nil {
		t.Fatal("expected double settlement to be rejected")
	}
}

func TestAccessControl(t *testing.T) {
	ctx := newTestLedger(t)
	disburseDemoLoan(t, ctx)

	// Only the escrow bank can credit collections.
	esc := &EscrowContract{}
	if err := esc.CreditCollection(ctx.as(bank), "LOAN-H1", "UTR-A", 100, "NACH"); err == nil {
		t.Fatal("expected non-escrow credit to be rejected")
	}
	// Only the originator can disburse.
	token := &TokenContract{}
	if err := token.Disburse(ctx.as(bank), "LOAN-X", "CLA-001", 1_000_000, 50_000, "2026-12-01"); err == nil {
		t.Fatal("expected partner-initiated disbursal to be rejected")
	}
	// Outsiders cannot report DPD.
	class := &ClassificationContract{}
	if _, err := class.ReportDPD(ctx.as(bank2), "LOAN-H1", 10, "2026-12-15"); err == nil {
		t.Fatal("expected outsider DPD report to be rejected")
	}
	// Outsiders cannot read private terms (and their peers would not even
	// hold the collection in a real network).
	cla := &CLAContract{}
	if _, err := cla.GetPrivateTerms(ctx.as(bank2), "CLA-001"); err == nil {
		t.Fatal("expected outsider private-terms read to be rejected")
	}
}

func TestPartialPaymentWaterfall(t *testing.T) {
	ctx := newTestLedger(t)
	disburseDemoLoan(t, ctx)
	esc := &EscrowContract{}
	settle := &SettlementContract{}
	// Rs 5,000 against Rs 7,500 interest due: fees fill first, the rest goes
	// to interest, principal gets nothing, outstanding is unchanged.
	if err := esc.CreditCollection(ctx.as(escrow), "LOAN-H1", "UTR-P", 500_000, "NACH"); err != nil {
		t.Fatal(err)
	}
	st, err := settle.ExecuteSettlement(ctx.as(escrow), "LOAN-H1", "UTR-P")
	if err != nil {
		t.Fatal(err)
	}
	if st.FeePaise != 75_000 || st.InterestPaise != 425_000 || st.PrincipalPaise != 0 {
		t.Fatalf("unexpected partial waterfall: %+v", st)
	}
	if st.OutstandingAfter != 50_000_000 {
		t.Fatalf("partial payment should not reduce principal: %d", st.OutstandingAfter)
	}
}

func TestSettlementRecordSerialises(t *testing.T) {
	// The settlement record is the payload of the SettlementExecuted event
	// consumed by the gateway; keep it JSON-clean.
	st := Settlement{DocType: typeSettlement, LoanID: "L", UTR: "U", Allocations: []Allocation{{MSP: nbfc}}}
	if _, err := json.Marshal(st); err != nil {
		t.Fatal(err)
	}
}
