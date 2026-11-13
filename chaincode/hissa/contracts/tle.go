package contracts

import (
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// TLEContract handles transfer of loan exposure: a seller proposes, the other
// original co-lender consents, the buyer accepts, and units move. What is
// re-papering and re-integration today becomes a three-step state change. The
// originator's 10% retention floor is enforced at execution.
type TLEContract struct {
	contractapi.Contract
}

// ProposeTransfer opens a transfer of units from the caller to buyerMSP.
func (t *TLEContract) ProposeTransfer(
	ctx contractapi.TransactionContextInterface,
	transferID string,
	loanID string,
	buyerMSP string,
	units int64,
	pricePaise int64,
) error {
	loan, err := getLoan(ctx, loanID)
	if err != nil {
		return err
	}
	if loan.Status != statusActive {
		return fmt.Errorf("loan %s is not active", loanID)
	}
	cla, err := getCLA(ctx, loan.CLAID)
	if err != nil {
		return err
	}
	seller, err := callerMSP(ctx)
	if err != nil {
		return err
	}
	if units <= 0 {
		return fmt.Errorf("units must be positive")
	}
	if buyerMSP == seller {
		return fmt.Errorf("cannot transfer units to yourself")
	}

	sellerUnits, err := getBalance(ctx, loanID, seller)
	if err != nil {
		return err
	}
	if sellerUnits < units {
		return fmt.Errorf("seller %s holds %d units, cannot transfer %d", seller, sellerUnits, units)
	}
	// RBI 2025: the originating RE must retain at least 10% for the life of
	// the loan. Checked here for fast failure and again at execution.
	if seller == cla.OriginatorMSP {
		if (sellerUnits-units)*bpsDenominator < loan.TotalUnits*minRetentionBps {
			return fmt.Errorf("transfer would drop originator below the 10%% retention floor")
		}
	}

	// Consent comes from the other original co-lender; if an outside party is
	// selling previously bought units, the originator consents as servicer.
	consentMSP := cla.OriginatorMSP
	if seller == cla.OriginatorMSP {
		consentMSP = cla.PartnerMSP
	}

	key, err := makeKey(ctx, typeTransfer, transferID)
	if err != nil {
		return err
	}
	var existing Transfer
	found, err := getJSON(ctx, key, &existing)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("transfer %s already exists", transferID)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}
	tr := Transfer{
		DocType:    typeTransfer,
		ID:         transferID,
		LoanID:     loanID,
		SellerMSP:  seller,
		BuyerMSP:   buyerMSP,
		ConsentMSP: consentMSP,
		Units:      units,
		PricePaise: pricePaise,
		Status:     statusProposed,
		ProposedAt: now,
	}
	if err := putJSON(ctx, key, tr); err != nil {
		return err
	}
	return emitEvent(ctx, "TransferProposed", tr)
}

// ConsentTransfer records the co-lender's consent.
func (t *TLEContract) ConsentTransfer(ctx contractapi.TransactionContextInterface, transferID string) error {
	tr, err := t.getTransfer(ctx, transferID)
	if err != nil {
		return err
	}
	if tr.Status != statusProposed {
		return fmt.Errorf("transfer %s is %s, not %s", transferID, tr.Status, statusProposed)
	}
	if _, err := requireMSP(ctx, tr.ConsentMSP); err != nil {
		return err
	}
	tr.Status = statusConsented
	key, err := makeKey(ctx, typeTransfer, transferID)
	if err != nil {
		return err
	}
	if err := putJSON(ctx, key, *tr); err != nil {
		return err
	}
	return emitEvent(ctx, "TransferConsented", tr)
}

// AcceptTransfer is the buyer's acceptance; it executes the unit movement.
func (t *TLEContract) AcceptTransfer(ctx contractapi.TransactionContextInterface, transferID string) error {
	tr, err := t.getTransfer(ctx, transferID)
	if err != nil {
		return err
	}
	if tr.Status != statusConsented {
		return fmt.Errorf("transfer %s is %s, needs co-lender consent before acceptance", transferID, tr.Status)
	}
	if _, err := requireMSP(ctx, tr.BuyerMSP); err != nil {
		return err
	}

	loan, err := getLoan(ctx, tr.LoanID)
	if err != nil {
		return err
	}
	cla, err := getCLA(ctx, loan.CLAID)
	if err != nil {
		return err
	}

	sellerUnits, err := getBalance(ctx, tr.LoanID, tr.SellerMSP)
	if err != nil {
		return err
	}
	if sellerUnits < tr.Units {
		return fmt.Errorf("seller %s no longer holds %d units", tr.SellerMSP, tr.Units)
	}
	if tr.SellerMSP == cla.OriginatorMSP {
		if (sellerUnits-tr.Units)*bpsDenominator < loan.TotalUnits*minRetentionBps {
			return fmt.Errorf("transfer would drop originator below the 10%% retention floor")
		}
	}

	buyerUnits, err := getBalance(ctx, tr.LoanID, tr.BuyerMSP)
	if err != nil {
		return err
	}
	if err := putBalance(ctx, tr.LoanID, tr.SellerMSP, sellerUnits-tr.Units); err != nil {
		return err
	}
	if err := putBalance(ctx, tr.LoanID, tr.BuyerMSP, buyerUnits+tr.Units); err != nil {
		return err
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}
	tr.Status = statusExecuted
	tr.ResolvedAt = now
	key, err := makeKey(ctx, typeTransfer, transferID)
	if err != nil {
		return err
	}
	if err := putJSON(ctx, key, *tr); err != nil {
		return err
	}
	return emitEvent(ctx, "TransferExecuted", tr)
}

// RejectTransfer lets the consenter or the buyer decline a pending transfer.
func (t *TLEContract) RejectTransfer(ctx contractapi.TransactionContextInterface, transferID string) error {
	tr, err := t.getTransfer(ctx, transferID)
	if err != nil {
		return err
	}
	if tr.Status != statusProposed && tr.Status != statusConsented {
		return fmt.Errorf("transfer %s is already %s", transferID, tr.Status)
	}
	if _, err := requireMSP(ctx, tr.ConsentMSP, tr.BuyerMSP, tr.SellerMSP); err != nil {
		return err
	}
	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}
	tr.Status = statusRejected
	tr.ResolvedAt = now
	key, err := makeKey(ctx, typeTransfer, transferID)
	if err != nil {
		return err
	}
	if err := putJSON(ctx, key, *tr); err != nil {
		return err
	}
	return emitEvent(ctx, "TransferRejected", tr)
}

// GetTransfer returns one transfer record.
func (t *TLEContract) GetTransfer(ctx contractapi.TransactionContextInterface, transferID string) (*Transfer, error) {
	return t.getTransfer(ctx, transferID)
}

func (t *TLEContract) getTransfer(ctx contractapi.TransactionContextInterface, transferID string) (*Transfer, error) {
	key, err := makeKey(ctx, typeTransfer, transferID)
	if err != nil {
		return nil, err
	}
	var tr Transfer
	found, err := getJSON(ctx, key, &tr)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("transfer %s does not exist", transferID)
	}
	return &tr, nil
}
