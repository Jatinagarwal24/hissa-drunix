package contracts

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// EscrowContract is the tokenised escrow ledger. Collection events from UPI
// AutoPay / NACH (delivered by the escrow bank's gateway) credit it; the
// settlement contract debits it. All disbursements and repayments routing
// through escrow is a hard requirement of the 2025 Directions.
type EscrowContract struct {
	contractapi.Contract
}

// CreditCollection records one inbound repayment credit. Caller must be the
// escrow bank of the loan's CLA. UTR must be unique per loan, which makes the
// webhook idempotent: a replayed NACH callback cannot double-credit.
func (e *EscrowContract) CreditCollection(
	ctx contractapi.TransactionContextInterface,
	loanID string,
	utr string,
	amountPaise int64,
	source string,
) error {
	loan, err := getLoan(ctx, loanID)
	if err != nil {
		return err
	}
	cla, err := getCLA(ctx, loan.CLAID)
	if err != nil {
		return err
	}
	if _, err := requireMSP(ctx, cla.EscrowMSP); err != nil {
		return err
	}
	if amountPaise <= 0 {
		return fmt.Errorf("collection amount must be positive")
	}
	if utr == "" {
		return fmt.Errorf("UTR is required")
	}

	collKey, err := makeKey(ctx, typeCollection, loanID, utr)
	if err != nil {
		return err
	}
	var existing Collection
	found, err := getJSON(ctx, collKey, &existing)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("collection with UTR %s already recorded for loan %s", utr, loanID)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}

	coll := Collection{
		DocType:     typeCollection,
		LoanID:      loanID,
		UTR:         utr,
		AmountPaise: amountPaise,
		Source:      source,
		ReceivedAt:  now,
		Settled:     false,
	}
	if err := putJSON(ctx, collKey, coll); err != nil {
		return err
	}

	escrowKey, err := makeKey(ctx, typeEscrow, loanID)
	if err != nil {
		return err
	}
	var acct EscrowAccount
	if _, err := getJSON(ctx, escrowKey, &acct); err != nil {
		return err
	}
	acct.DocType = typeEscrow
	acct.LoanID = loanID
	acct.BalancePaise += amountPaise
	acct.UpdatedAt = now
	if err := putJSON(ctx, escrowKey, acct); err != nil {
		return err
	}

	return emitEvent(ctx, "CollectionReceived", map[string]any{
		"loanID":      loanID,
		"utr":         utr,
		"amountPaise": amountPaise,
		"source":      source,
	})
}

// GetEscrow returns a loan's escrow account state.
func (e *EscrowContract) GetEscrow(ctx contractapi.TransactionContextInterface, loanID string) (*EscrowAccount, error) {
	key, err := makeKey(ctx, typeEscrow, loanID)
	if err != nil {
		return nil, err
	}
	var acct EscrowAccount
	found, err := getJSON(ctx, key, &acct)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no escrow account for loan %s", loanID)
	}
	return &acct, nil
}

// GetCollection returns one recorded collection.
func (e *EscrowContract) GetCollection(ctx contractapi.TransactionContextInterface, loanID, utr string) (*Collection, error) {
	key, err := makeKey(ctx, typeCollection, loanID, utr)
	if err != nil {
		return nil, err
	}
	var coll Collection
	found, err := getJSON(ctx, key, &coll)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no collection %s for loan %s", utr, loanID)
	}
	return &coll, nil
}

// ListCollections returns all collections recorded against a loan.
func (e *EscrowContract) ListCollections(ctx contractapi.TransactionContextInterface, loanID string) ([]*Collection, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(typeCollection, []string{loanID})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []*Collection
	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, err
		}
		var coll Collection
		if err := json.Unmarshal(kv.Value, &coll); err != nil {
			return nil, err
		}
		out = append(out, &coll)
	}
	return out, nil
}
