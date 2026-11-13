package contracts

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// SettlementContract executes the repayment waterfall. One deterministic
// function replaces the batch-file reconciliation between two LMSs: fees,
// then interest, then principal, each split across the current unit holders
// pro rata, settled T+0, netted into one RTGS instruction per bank per day.
type SettlementContract struct {
	contractapi.Contract
}

// ExecuteSettlement settles one unsettled collection through the waterfall.
// Caller must be the escrow bank or either lender on the CLA; the outcome is
// identical whoever triggers it, because the math is pure ledger state.
func (s *SettlementContract) ExecuteSettlement(
	ctx contractapi.TransactionContextInterface,
	loanID string,
	utr string,
) (*Settlement, error) {
	loan, err := getLoan(ctx, loanID)
	if err != nil {
		return nil, err
	}
	cla, err := getCLA(ctx, loan.CLAID)
	if err != nil {
		return nil, err
	}
	if _, err := requireMSP(ctx, cla.EscrowMSP, cla.OriginatorMSP, cla.PartnerMSP); err != nil {
		return nil, err
	}

	collKey, err := makeKey(ctx, typeCollection, loanID, utr)
	if err != nil {
		return nil, err
	}
	var coll Collection
	found, err := getJSON(ctx, collKey, &coll)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no collection %s for loan %s", utr, loanID)
	}
	if coll.Settled {
		return nil, fmt.Errorf("collection %s is already settled", utr)
	}

	holders, err := loanHolders(ctx, loanID)
	if err != nil {
		return nil, err
	}
	if len(holders) == 0 {
		return nil, fmt.Errorf("loan %s has no unit holders", loanID)
	}

	now, err := txTime(ctx)
	if err != nil {
		return nil, err
	}
	valueDate := now.Format("2006-01-02")

	// Accrued monthly interest on the outstanding balance, then the
	// originator's servicing fee carved out of that interest.
	interestDue := loan.OutstandingPaise * loan.AnnualRateBps / (bpsDenominator * 12)
	feeDue := interestDue * cla.ServicingFeeBps / bpsDenominator

	available := coll.AmountPaise
	feePaid := min64(available, feeDue)
	available -= feePaid
	interestPaid := min64(available, interestDue-feeDue)
	available -= interestPaid
	principalPaid := min64(available, loan.OutstandingPaise)
	available -= principalPaid
	unapplied := available

	allocs := make([]Allocation, 0, len(holders))
	allocIdx := map[string]int{}
	for _, h := range holders {
		allocIdx[h.MSP] = len(allocs)
		allocs = append(allocs, Allocation{MSP: h.MSP})
	}

	// Servicing fee goes to the originator in full.
	if feePaid > 0 {
		if idx, ok := allocIdx[cla.OriginatorMSP]; ok {
			allocs[idx].FeePaise = feePaid
		} else {
			// Originator sold out entirely (cannot happen under the retention
			// floor, but never let money vanish): fold the fee into interest.
			interestPaid += feePaid
			feePaid = 0
		}
	}

	// Interest and principal split pro rata by units; integer remainders go
	// to the originator as servicer, so every paise is accounted for.
	distribute := func(total int64, set func(i int, v int64)) {
		if total <= 0 {
			return
		}
		var assigned int64
		for i, h := range holders {
			share := total * h.Units / loan.TotalUnits
			set(i, share)
			assigned += share
		}
		if rem := total - assigned; rem > 0 {
			idx, ok := allocIdx[cla.OriginatorMSP]
			if !ok {
				idx = 0
			}
			set(idx, rem)
		}
	}
	distribute(interestPaid, func(i int, v int64) { allocs[i].InterestPaise += v })
	distribute(principalPaid, func(i int, v int64) { allocs[i].PrincipalPaise += v })

	for i := range allocs {
		allocs[i].TotalPaise = allocs[i].FeePaise + allocs[i].InterestPaise + allocs[i].PrincipalPaise
	}

	// Apply state changes: escrow debit, outstanding reduction, collection
	// marked settled, netted RTGS accumulation per lender for the value date.
	escrowKey, err := makeKey(ctx, typeEscrow, loanID)
	if err != nil {
		return nil, err
	}
	var acct EscrowAccount
	if _, err := getJSON(ctx, escrowKey, &acct); err != nil {
		return nil, err
	}
	settledTotal := feePaid + interestPaid + principalPaid
	if acct.BalancePaise < settledTotal {
		return nil, fmt.Errorf("escrow balance %d is below settlement total %d", acct.BalancePaise, settledTotal)
	}
	acct.BalancePaise -= settledTotal
	acct.UpdatedAt = now.Format("2006-01-02T15:04:05Z07:00")
	if err := putJSON(ctx, escrowKey, acct); err != nil {
		return nil, err
	}

	loan.OutstandingPaise -= principalPaid
	if loan.OutstandingPaise == 0 {
		loan.Status = statusClosed
	}
	loanKey, err := makeKey(ctx, typeLoan, loanID)
	if err != nil {
		return nil, err
	}
	if err := putJSON(ctx, loanKey, loan); err != nil {
		return nil, err
	}

	coll.Settled = true
	if err := putJSON(ctx, collKey, coll); err != nil {
		return nil, err
	}

	// RTGS netting is derived, never accumulated: each settlement writes one
	// detail row keyed by its own txID, so a month-start burst of concurrent
	// settlements shares no keys and cannot MVCC-conflict. GetRTGSNet sums
	// the rows on read (and the SQL state store nets them in one GROUP BY).
	for _, a := range allocs {
		if a.TotalPaise == 0 {
			continue
		}
		rtgsKey, err := makeKey(ctx, typeRTGS, valueDate, a.MSP, ctx.GetStub().GetTxID())
		if err != nil {
			return nil, err
		}
		detail := RTGSNet{DocType: typeRTGS, ValueDate: valueDate, MSP: a.MSP, AmountPaise: a.TotalPaise}
		if err := putJSON(ctx, rtgsKey, detail); err != nil {
			return nil, err
		}
	}

	settlement := Settlement{
		DocType:               typeSettlement,
		LoanID:                loanID,
		UTR:                   utr,
		CollectedPaise:        coll.AmountPaise,
		FeePaise:              feePaid,
		InterestPaise:         interestPaid,
		PrincipalPaise:        principalPaid,
		UnappliedPaise:        unapplied,
		Allocations:           allocs,
		OutstandingAfter:      loan.OutstandingPaise,
		SettledAt:             now.Format("2006-01-02T15:04:05Z07:00"),
		ValueDate:             valueDate,
		WaterfallOrderApplied: cla.WaterfallOrder,
	}
	settleKey, err := makeKey(ctx, typeSettlement, loanID, utr)
	if err != nil {
		return nil, err
	}
	if err := putJSON(ctx, settleKey, settlement); err != nil {
		return nil, err
	}

	if err := emitEvent(ctx, "SettlementExecuted", settlement); err != nil {
		return nil, err
	}
	return &settlement, nil
}

// GetSettlement returns the settlement record for one collection.
func (s *SettlementContract) GetSettlement(ctx contractapi.TransactionContextInterface, loanID, utr string) (*Settlement, error) {
	key, err := makeKey(ctx, typeSettlement, loanID, utr)
	if err != nil {
		return nil, err
	}
	var st Settlement
	found, err := getJSON(ctx, key, &st)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no settlement for collection %s on loan %s", utr, loanID)
	}
	return &st, nil
}

// GetRTGSNet nets one lender's payout for one value date by summing the
// per-settlement detail rows.
func (s *SettlementContract) GetRTGSNet(ctx contractapi.TransactionContextInterface, valueDate, msp string) (*RTGSNet, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(typeRTGS, []string{valueDate, msp})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	net := RTGSNet{DocType: typeRTGS, ValueDate: valueDate, MSP: msp}
	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, err
		}
		var detail RTGSNet
		if err := json.Unmarshal(kv.Value, &detail); err != nil {
			return nil, err
		}
		net.AmountPaise += detail.AmountPaise
	}
	return &net, nil
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
