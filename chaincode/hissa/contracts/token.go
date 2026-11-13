package contracts

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// TokenContract mints and tracks loan participation units. One unit equals
// one rupee of disbursed principal, so an 80:20 split of a Rs 10,000 loan is
// 8,000 and 2,000 units. The partner's share exists from the moment of
// disbursal, which is what removes the 15-day transfer window entirely.
type TokenContract struct {
	contractapi.Contract
}

// Disburse tokenises a new loan under a CLA. Caller must be the originating
// RE. loanID must be a hashed loan reference; borrower PII never reaches the
// shared channel.
func (t *TokenContract) Disburse(
	ctx contractapi.TransactionContextInterface,
	loanID string,
	claID string,
	principalPaise int64,
	emiPaise int64,
	firstDueDate string,
) error {
	cla, err := getCLA(ctx, claID)
	if err != nil {
		return err
	}
	if cla.Status != statusActive {
		return fmt.Errorf("CLA %s is not active", claID)
	}
	if _, err := requireMSP(ctx, cla.OriginatorMSP); err != nil {
		return err
	}
	if principalPaise <= 0 {
		return fmt.Errorf("principal must be positive")
	}
	if principalPaise%100 != 0 {
		return fmt.Errorf("principal must be a whole number of rupees")
	}
	if emiPaise <= 0 {
		return fmt.Errorf("EMI must be positive")
	}

	loanKey, err := makeKey(ctx, typeLoan, loanID)
	if err != nil {
		return err
	}
	var existing Loan
	found, err := getJSON(ctx, loanKey, &existing)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("loan %s already exists", loanID)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}

	totalUnits := principalPaise / 100
	originatorUnits := totalUnits * cla.OriginatorShareBps / bpsDenominator
	partnerUnits := totalUnits - originatorUnits
	// Defence in depth: the CLA already validated the ratio, but the retention
	// floor must hold on the actual integer unit split too.
	if originatorUnits*bpsDenominator < totalUnits*minRetentionBps ||
		partnerUnits*bpsDenominator < totalUnits*minRetentionBps {
		return fmt.Errorf("unit split %d/%d violates the 10%% retention floor", originatorUnits, partnerUnits)
	}

	loan := Loan{
		DocType:          typeLoan,
		ID:               loanID,
		CLAID:            claID,
		PrincipalPaise:   principalPaise,
		OutstandingPaise: principalPaise,
		EMIPaise:         emiPaise,
		AnnualRateBps:    cla.AnnualRateBps,
		TotalUnits:       totalUnits,
		DisbursedAt:      now,
		NextDueDate:      firstDueDate,
		Status:           statusActive,
	}
	if err := putJSON(ctx, loanKey, loan); err != nil {
		return err
	}
	if err := putBalance(ctx, loanID, cla.OriginatorMSP, originatorUnits); err != nil {
		return err
	}
	if err := putBalance(ctx, loanID, cla.PartnerMSP, partnerUnits); err != nil {
		return err
	}

	escrowKey, err := makeKey(ctx, typeEscrow, loanID)
	if err != nil {
		return err
	}
	if err := putJSON(ctx, escrowKey, EscrowAccount{DocType: typeEscrow, LoanID: loanID, BalancePaise: 0, UpdatedAt: now}); err != nil {
		return err
	}

	classKey, err := makeKey(ctx, typeClass, loanID)
	if err != nil {
		return err
	}
	cls := Classification{
		DocType:     typeClass,
		LoanID:      loanID,
		LenderViews: map[string]LenderView{},
		Effective:   bucketStandard,
		UpdatedAt:   now,
		UpdatedBy:   cla.OriginatorMSP,
	}
	if err := putJSON(ctx, classKey, cls); err != nil {
		return err
	}

	claKey, err := makeKey(ctx, typeCLA, claID)
	if err != nil {
		return err
	}
	cla.TotalDisbursedPaise += principalPaise
	if err := putJSON(ctx, claKey, cla); err != nil {
		return err
	}

	return emitEvent(ctx, "LoanDisbursed", map[string]any{
		"loanID":          loanID,
		"claID":           claID,
		"principalPaise":  principalPaise,
		"originatorUnits": originatorUnits,
		"partnerUnits":    partnerUnits,
	})
}

// GetLoan returns a loan's public state.
func (t *TokenContract) GetLoan(ctx contractapi.TransactionContextInterface, loanID string) (*Loan, error) {
	return getLoan(ctx, loanID)
}

// BalanceOf returns one holder's units in a loan.
func (t *TokenContract) BalanceOf(ctx contractapi.TransactionContextInterface, loanID, msp string) (int64, error) {
	if _, err := getLoan(ctx, loanID); err != nil {
		return 0, err
	}
	return getBalance(ctx, loanID, msp)
}

// Holders returns all unit holders of a loan.
func (t *TokenContract) Holders(ctx contractapi.TransactionContextInterface, loanID string) ([]Balance, error) {
	if _, err := getLoan(ctx, loanID); err != nil {
		return nil, err
	}
	return loanHolders(ctx, loanID)
}

// ListLoans returns every loan on the channel (supervisory / demo query).
func (t *TokenContract) ListLoans(ctx contractapi.TransactionContextInterface) ([]*Loan, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(typeLoan, []string{})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []*Loan
	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, err
		}
		var loan Loan
		if err := json.Unmarshal(kv.Value, &loan); err != nil {
			return nil, err
		}
		out = append(out, &loan)
	}
	return out, nil
}
