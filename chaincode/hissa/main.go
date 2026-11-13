package main

import (
	"log"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"

	"github.com/Jatinagarwal24/hissa-drunix/chaincode/hissa/contracts"
)

func main() {
	cla := &contracts.CLAContract{}
	cla.Name = "cla"
	token := &contracts.TokenContract{}
	token.Name = "token"
	escrow := &contracts.EscrowContract{}
	escrow.Name = "escrow"
	settlement := &contracts.SettlementContract{}
	settlement.Name = "settlement"
	classification := &contracts.ClassificationContract{}
	classification.Name = "classification"
	tle := &contracts.TLEContract{}
	tle.Name = "tle"
	dlg := &contracts.DLGContract{}
	dlg.Name = "dlg"

	chaincode, err := contractapi.NewChaincode(cla, token, escrow, settlement, classification, tle, dlg)
	if err != nil {
		log.Panicf("failed to create HISSA chaincode: %v", err)
	}
	chaincode.DefaultContract = cla.GetName()

	if err := chaincode.Start(); err != nil {
		log.Panicf("failed to start HISSA chaincode: %v", err)
	}
}
