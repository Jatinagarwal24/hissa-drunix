package contracts

import (
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// DLGContract tracks default loss guarantees. The RBI DLG guidelines cap the
// guarantee at 5% of the amount disbursed under the arrangement; here the cap
// is a property of the ledger, not an SOP: an invocation that would breach it
// cannot be endorsed.
type DLGContract struct {
	contractapi.Contract
}

// RegisterDLG activates a DLG for a CLA. Caller must be the originating RE
// (the DLG provider under the guidelines).
func (d *DLGContract) RegisterDLG(
	ctx contractapi.TransactionContextInterface,
	claID string,
	collateralRef string,
) error {
	cla, err := getCLA(ctx, claID)
	if err != nil {
		return err
	}
	if _, err := requireMSP(ctx, cla.OriginatorMSP); err != nil {
		return err
	}
	if cla.DLGCapBps <= 0 {
		return fmt.Errorf("CLA %s has no DLG cap configured", claID)
	}

	key, err := makeKey(ctx, typeDLG, claID)
	if err != nil {
		return err
	}
	var existing DLG
	found, err := getJSON(ctx, key, &existing)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("DLG for CLA %s already registered", claID)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}
	dlg := DLG{
		DocType:       typeDLG,
		CLAID:         claID,
		CapBps:        cla.DLGCapBps,
		CollateralRef: collateralRef,
		InvokedPaise:  0,
		RegisteredAt:  now,
	}
	if err := putJSON(ctx, key, dlg); err != nil {
		return err
	}
	return emitEvent(ctx, "DLGRegistered", dlg)
}

// InvokeDLG draws on the guarantee for an NPA loan. Caller must be the
// partner RE (the beneficiary). The cumulative draw is capped at CapBps of
// the total disbursed under the CLA.
func (d *DLGContract) InvokeDLG(
	ctx contractapi.TransactionContextInterface,
	claID string,
	loanID string,
	amountPaise int64,
) (*DLG, error) {
	cla, err := getCLA(ctx, claID)
	if err != nil {
		return nil, err
	}
	if _, err := requireMSP(ctx, cla.PartnerMSP); err != nil {
		return nil, err
	}
	if amountPaise <= 0 {
		return nil, fmt.Errorf("DLG invocation amount must be positive")
	}

	loan, err := getLoan(ctx, loanID)
	if err != nil {
		return nil, err
	}
	if loan.CLAID != claID {
		return nil, fmt.Errorf("loan %s does not belong to CLA %s", loanID, claID)
	}

	classKey, err := makeKey(ctx, typeClass, loanID)
	if err != nil {
		return nil, err
	}
	var cls Classification
	foundCls, err := getJSON(ctx, classKey, &cls)
	if err != nil {
		return nil, err
	}
	if !foundCls || cls.Effective != bucketNPA {
		return nil, fmt.Errorf("DLG can only be invoked for an NPA loan; loan %s is %s", loanID, cls.Effective)
	}

	key, err := makeKey(ctx, typeDLG, claID)
	if err != nil {
		return nil, err
	}
	var dlg DLG
	found, err := getJSON(ctx, key, &dlg)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no DLG registered for CLA %s", claID)
	}

	capPaise := cla.TotalDisbursedPaise * dlg.CapBps / bpsDenominator
	if dlg.InvokedPaise+amountPaise > capPaise {
		return nil, fmt.Errorf(
			"invocation of %d paise would breach the DLG cap: %d of %d paise already drawn",
			amountPaise, dlg.InvokedPaise, capPaise)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return nil, err
	}
	dlg.InvokedPaise += amountPaise
	dlg.LastInvokedLoan = loanID
	dlg.LastInvokedAt = now
	if err := putJSON(ctx, key, dlg); err != nil {
		return nil, err
	}
	if err := emitEvent(ctx, "DLGInvoked", map[string]any{
		"claID":       claID,
		"loanID":      loanID,
		"amountPaise": amountPaise,
		"totalDrawn":  dlg.InvokedPaise,
		"capPaise":    capPaise,
	}); err != nil {
		return nil, err
	}
	return &dlg, nil
}

// GetDLG returns the DLG state for a CLA.
func (d *DLGContract) GetDLG(ctx contractapi.TransactionContextInterface, claID string) (*DLG, error) {
	key, err := makeKey(ctx, typeDLG, claID)
	if err != nil {
		return nil, err
	}
	var dlg DLG
	found, err := getJSON(ctx, key, &dlg)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no DLG registered for CLA %s", claID)
	}
	return &dlg, nil
}
