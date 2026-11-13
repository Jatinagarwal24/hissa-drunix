#!/usr/bin/env python3
"""Generates the HISSA four-org DRUNIX network configuration.

Emits into ./generated :
  crypto-config/      cryptogen inputs (orderer + one per org)
  configtx/configtx.yaml
  compose.yaml        full network: orderer, per org LP+CP+VSCC+KeyDB, shared YugabyteDB
  collections.json    private data collection for the lender pair

Topology per org: peer0 = lite peer (endorsement), peer1 = committing peer
(validation+commit), peer2 = stateless VSCC validation service. All three of
an org share one logical YugabyteDB database ({org}_state) on a single shared
YugabyteDB container, and one KeyDB transient store per org.
"""

import json
import os
import textwrap

HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(HERE, "generated")

DOMAIN = "example.com"
NETWORK = "drunix_hissa"
IMAGE_PEER = "npcioss/drunix-peer:1.0.0"
IMAGE_ORDERER = "npcioss/drunix-orderer:1.0.0"
IMAGE_VSCC = "npcioss/drunix-vscc:1.0.0"
IMAGE_YUGABYTE = "yugabytedb/yugabyte:2025.2.0.0-b131"
IMAGE_KEYDB = "eqalpha/keydb"
DOCKER_SOCK = "/var/run/docker.sock"

# org key, MSP ID, lite peer port, committing peer port, vscc port, ops base, keydb host port
ORGS = [
    {"key": "nbfc",   "msp": "NbfcMSP",   "lp": 7051,  "cp": 7061,  "vs": 7071,  "ops": 9444, "keydb": 6479},
    {"key": "bank",   "msp": "BankMSP",   "lp": 9051,  "cp": 9061,  "vs": 9071,  "ops": 9544, "keydb": 6489},
    {"key": "escrow", "msp": "EscrowMSP", "lp": 11051, "cp": 11061, "vs": 11071, "ops": 9644, "keydb": 6499},
    {"key": "rbi",    "msp": "RbiMSP",    "lp": 12051, "cp": 12061, "vs": 12071, "ops": 9744, "keydb": 6509},
]


def org_domain(o):
    return f"{o['key']}.{DOMAIN}"


def peer_host(o, n):
    return f"peer{n}.{org_domain(o)}"


def write(path, content):
    full = os.path.join(OUT, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8", newline="\n") as fh:
        fh.write(content)
    print("wrote", os.path.relpath(full, HERE))


# ---------------------------------------------------------------- cryptogen
def gen_crypto():
    write("crypto-config/crypto-config-orderer.yaml", textwrap.dedent(f"""\
        OrdererOrgs:
          - Name: Orderer
            Domain: {DOMAIN}
            EnableNodeOUs: true
            Specs:
              - Hostname: orderer
                SANS:
                  - localhost
        """))
    for o in ORGS:
        write(f"crypto-config/crypto-config-{o['key']}.yaml", textwrap.dedent(f"""\
            PeerOrgs:
              - Name: {o['msp'].removesuffix('MSP')}
                Domain: {org_domain(o)}
                EnableNodeOUs: true
                Template:
                  Count: 3
                  SANS:
                    - localhost
                Users:
                  Count: 1
            """))


# ---------------------------------------------------------------- configtx
def gen_configtx():
    org_blocks = []
    for o in ORGS:
        org_blocks.append(textwrap.indent(textwrap.dedent(f"""\
            - &{o['msp']}
              Name: {o['msp']}
              ID: {o['msp']}
              MSPDir: ../organizations/peerOrganizations/{org_domain(o)}/msp
              Policies:
                Readers:
                  Type: Signature
                  Rule: "OR('{o['msp']}.admin', '{o['msp']}.peer', '{o['msp']}.client')"
                Writers:
                  Type: Signature
                  Rule: "OR('{o['msp']}.admin', '{o['msp']}.client')"
                Admins:
                  Type: Signature
                  Rule: "OR('{o['msp']}.admin')"
                Endorsement:
                  Type: Signature
                  Rule: "OR('{o['msp']}.peer')"
              AnchorPeers:
                - Host: {peer_host(o, 0)}
                  Port: {o['lp']}
            """), "  "))

    orgs_yaml = "\n".join(org_blocks)
    org_refs = "\n".join(f"        - *{o['msp']}" for o in ORGS)

    write("configtx/configtx.yaml", textwrap.dedent(f"""\
        ---
        Organizations:
          - &OrdererOrg
            Name: OrdererOrg
            ID: OrdererMSP
            MSPDir: ../organizations/ordererOrganizations/{DOMAIN}/msp
            Policies:
              Readers:
                Type: Signature
                Rule: "OR('OrdererMSP.member')"
              Writers:
                Type: Signature
                Rule: "OR('OrdererMSP.member')"
              Admins:
                Type: Signature
                Rule: "OR('OrdererMSP.admin')"
            OrdererEndpoints:
              - orderer.{DOMAIN}:7050
        """) + orgs_yaml + textwrap.dedent(f"""
        Capabilities:
          Channel: &ChannelCapabilities
            V2_0: true
          Orderer: &OrdererCapabilities
            V2_0: true
          Application: &ApplicationCapabilities
            V2_5: true

        Application: &ApplicationDefaults
          Organizations:
          Policies:
            Readers:
              Type: ImplicitMeta
              Rule: "ANY Readers"
            Writers:
              Type: ImplicitMeta
              Rule: "ANY Writers"
            Admins:
              Type: ImplicitMeta
              Rule: "MAJORITY Admins"
            LifecycleEndorsement:
              Type: ImplicitMeta
              Rule: "MAJORITY Endorsement"
            Endorsement:
              Type: ImplicitMeta
              Rule: "MAJORITY Endorsement"
          Capabilities:
            <<: *ApplicationCapabilities

        Orderer: &OrdererDefaults
          Addresses:
            - orderer.{DOMAIN}:7050
          BatchTimeout: 2s
          BatchSize:
            MaxMessageCount: 500
            AbsoluteMaxBytes: 99 MB
            PreferredMaxBytes: 2 MB
          Organizations:
          Policies:
            Readers:
              Type: ImplicitMeta
              Rule: "ANY Readers"
            Writers:
              Type: ImplicitMeta
              Rule: "ANY Writers"
            Admins:
              Type: ImplicitMeta
              Rule: "MAJORITY Admins"
            BlockValidation:
              Type: ImplicitMeta
              Rule: "ANY Writers"

        Channel: &ChannelDefaults
          Policies:
            Readers:
              Type: ImplicitMeta
              Rule: "ANY Readers"
            Writers:
              Type: ImplicitMeta
              Rule: "ANY Writers"
            Admins:
              Type: ImplicitMeta
              Rule: "MAJORITY Admins"
          Capabilities:
            <<: *ChannelCapabilities

        Profiles:
          HissaChannel:
            <<: *ChannelDefaults
            Orderer:
              <<: *OrdererDefaults
              OrdererType: etcdraft
              EtcdRaft:
                Consenters:
                  - Host: orderer.{DOMAIN}
                    Port: 7050
                    ClientTLSCert: ../organizations/ordererOrganizations/{DOMAIN}/orderers/orderer.{DOMAIN}/tls/server.crt
                    ServerTLSCert: ../organizations/ordererOrganizations/{DOMAIN}/orderers/orderer.{DOMAIN}/tls/server.crt
              Organizations:
                - *OrdererOrg
              Capabilities: *OrdererCapabilities
            Application:
              <<: *ApplicationDefaults
              Organizations:
                __ORG_REFS__
              Capabilities: *ApplicationCapabilities
        """).replace("__ORG_REFS__", org_refs.lstrip()))


# ---------------------------------------------------------------- compose
def sqldb_env(o):
    return [
        "CORE_LEDGER_STATE_STATEDATABASE=sqldb",
        "CORE_LEDGER_STATE_SQLDBCONFIG_ADDRESS=yugabyte-hissa",
        "CORE_LEDGER_STATE_SQLDBCONFIG_PORT=5433",
        f"CORE_LEDGER_STATE_SQLDBCONFIG_DBNAME={o['key']}_state",
        "CORE_LEDGER_STATE_SQLDBCONFIG_USER=yugabyte",
        "CORE_LEDGER_STATE_SQLDBCONFIG_PASSWORD=yugabyte",
        "CORE_LEDGER_STATE_SQLDBCONFIG_SSLMODE=disable",
        "CORE_LEDGER_STATE_SQLDBCONFIG_PREPARESTATEMENT=true",
        "CORE_LEDGER_STATE_SQLDBCONFIG_BATCHSIZE=100",
        "CORE_LEDGER_STATE_SQLDBCONFIG_MAXIDLECONNS=50",
        "CORE_LEDGER_STATE_SQLDBCONFIG_MAXOPENCONNS=50",
        "CORE_LEDGER_STATE_SQLDBCONFIG_CONNMAXLIFETIME=60m",
    ]


def kvstore_env(o):
    return [
        "CORE_PEER_KVSTORE_ENABLED=true",
        f"CORE_PEER_KVSTORE_ADDRESS=keydb-{o['key']}:6379",
        "CORE_PEER_KVSTORE_PASSWORD=",
        "CORE_PEER_KVSTORE_POOLFIFO=true",
        "CORE_PEER_KVSTORE_POOLSIZE=30",
        "CORE_PEER_KVSTORE_MINIDLECONNS=30",
        "CORE_PEER_KVSTORE_MAXACTIVECONNS=30",
        "CORE_PEER_KVSTORE_CONNMAXIDLETIME=10m",
        "CORE_PEER_KVSTORE_DB=0",
        f"CORE_PEER_KVSTORE_REPLICAADDRESS=keydb-{o['key']}:6379",
    ]


def common_peer_env(o, host, port, ops):
    return [
        "FABRIC_CFG_PATH=/etc/hyperledger/peercfg",
        "FABRIC_LOGGING_SPEC=INFO",
        "CORE_PEER_TLS_ENABLED=true",
        "CORE_PEER_PROFILE_ENABLED=false",
        "CORE_PEER_TLS_CERT_FILE=/etc/hyperledger/fabric/tls/server.crt",
        "CORE_PEER_TLS_KEY_FILE=/etc/hyperledger/fabric/tls/server.key",
        "CORE_PEER_TLS_ROOTCERT_FILE=/etc/hyperledger/fabric/tls/ca.crt",
        f"CORE_PEER_ID={host}",
        f"CORE_PEER_ADDRESS={host}:{port}",
        f"CORE_PEER_LISTENADDRESS=0.0.0.0:{port}",
        f"CORE_PEER_GOSSIP_BOOTSTRAP={host}:{port}",
        f"CORE_PEER_GOSSIP_EXTERNALENDPOINT={host}:{port}",
        f"CORE_PEER_LOCALMSPID={o['msp']}",
        "CORE_PEER_MSPCONFIGPATH=/etc/hyperledger/fabric/msp",
        f"CORE_OPERATIONS_LISTENADDRESS={host}:{ops}",
        "CORE_METRICS_PROVIDER=prometheus",
        "CORE_CHAINCODE_EXECUTETIMEOUT=300s",
        "CORE_PEER_GOSSIP_ORGLEADER=true",
        "CORE_PEER_GOSSIP_STATE_ENABLED=false",
        "CORE_PEER_GOSSIP_USELEADERELECTION=false",
        "CORE_PEER_DELIVERYCLIENT_BLOCKGOSSIPENABLED=false",
    ]


def yaml_env(envs):
    return "".join(f"      - {e}\n" for e in envs)


def peer_dir(o, n):
    return f"./organizations/peerOrganizations/{org_domain(o)}/peers/{peer_host(o, n)}"


def gen_compose():
    s = []
    s.append("volumes:\n")
    s.append(f"  orderer.{DOMAIN}:\n")
    for o in ORGS:
        for n in (0, 1):
            s.append(f"  {peer_host(o, n)}:\n")
    s.append(f"\nnetworks:\n  hissa:\n    name: {NETWORK}\n\nservices:\n\n")

    # shared state DB and per-org keydb
    s.append(textwrap.indent(textwrap.dedent(f"""\
      yugabyte-hissa:
        container_name: yugabyte-hissa
        image: {IMAGE_YUGABYTE}
        command: ["bin/yugabyted", "start", "--background=false"]
        labels:
          service: drunix
        ports:
          - "5433:5433"
        networks:
          - hissa

    """), "  "))
    for o in ORGS:
        s.append(textwrap.indent(textwrap.dedent(f"""\
          keydb-{o['key']}:
            container_name: keydb-{o['key']}
            image: {IMAGE_KEYDB}
            command: ["keydb-server", "/etc/keydb/keydb.conf"]
            labels:
              service: drunix
            environment:
              - ALLOW_EMPTY_PASSWORD=yes
            ports:
              - "{o['keydb']}:6379"
            networks:
              - hissa

        """), "  "))

    # orderer
    s.append(textwrap.indent(textwrap.dedent(f"""\
      orderer.{DOMAIN}:
        container_name: orderer.{DOMAIN}
        image: {IMAGE_ORDERER}
        labels:
          service: drunix
        environment:
          - ORDERER_SNAPSHOTINTERVAL="16777216"
          - ORDERER_CONSENSUS_WALDIR=/tmp/drunix-sharding/data_store/orderer/etcdraft/wal
          - ORDERER_CONSENSUS_SNAPDIR=/tmp/drunix-sharding/data_store/orderer/etcdraft/snapshot
          - ORDERER_GENERAL_MVCCENABLED=false
          - ORDERER_FILELEDGER_KVSTORE="/tmp/drunix-sharding/dev_setup/data_store/orderer/kvstore"
          - ORDERER_FILELEDGER_LOCATION="/tmp/drunix-sharding/dev_setup/data_store/orderer/blocks"
          - ORDERER_FILELEDGER_KVSTORECACHESIZE=2147483
          - ORDERER_FILELEDGER_ORGBLOCKCACHESIZE=107374
          - ORDERER_GENERAL_MAXBATCHSIZE=5000
          - ORDERER_GENERAL_BLOCKCUTTIME=2
          - FABRIC_LOGGING_SPEC=INFO
          - ORDERER_GENERAL_LISTENADDRESS=0.0.0.0
          - ORDERER_GENERAL_LISTENPORT=7050
          - ORDERER_GENERAL_LOCALMSPID=OrdererMSP
          - ORDERER_GENERAL_LOCALMSPDIR=/var/hyperledger/orderer/msp
          - ORDERER_GENERAL_TLS_ENABLED=true
          - ORDERER_GENERAL_TLS_PRIVATEKEY=/var/hyperledger/orderer/tls/server.key
          - ORDERER_GENERAL_TLS_CERTIFICATE=/var/hyperledger/orderer/tls/server.crt
          - ORDERER_GENERAL_TLS_ROOTCAS=[/var/hyperledger/orderer/tls/ca.crt]
          - ORDERER_GENERAL_CLUSTER_CLIENTCERTIFICATE=/var/hyperledger/orderer/tls/server.crt
          - ORDERER_GENERAL_CLUSTER_CLIENTPRIVATEKEY=/var/hyperledger/orderer/tls/server.key
          - ORDERER_GENERAL_CLUSTER_ROOTCAS=[/var/hyperledger/orderer/tls/ca.crt]
          - ORDERER_GENERAL_BOOTSTRAPMETHOD=none
          - ORDERER_CHANNELPARTICIPATION_ENABLED=true
          - ORDERER_ADMIN_TLS_ENABLED=true
          - ORDERER_ADMIN_TLS_CERTIFICATE=/var/hyperledger/orderer/tls/server.crt
          - ORDERER_ADMIN_TLS_PRIVATEKEY=/var/hyperledger/orderer/tls/server.key
          - ORDERER_ADMIN_TLS_ROOTCAS=[/var/hyperledger/orderer/tls/ca.crt]
          - ORDERER_ADMIN_TLS_CLIENTROOTCAS=[/var/hyperledger/orderer/tls/ca.crt]
          - ORDERER_ADMIN_LISTENADDRESS=0.0.0.0:7053
          - ORDERER_OPERATIONS_LISTENADDRESS=orderer.{DOMAIN}:9443
          - ORDERER_METRICS_PROVIDER=prometheus
        working_dir: /root
        command: orderer
        volumes:
          - ./organizations/ordererOrganizations/{DOMAIN}/orderers/orderer.{DOMAIN}/msp:/var/hyperledger/orderer/msp
          - ./organizations/ordererOrganizations/{DOMAIN}/orderers/orderer.{DOMAIN}/tls/:/var/hyperledger/orderer/tls
          - orderer.{DOMAIN}:/var/hyperledger/production/orderer
        ports:
          - 7050:7050
          - 7053:7053
          - 9443:9443
        networks:
          - hissa

    """), "  "))

    for o in ORGS:
        lp, cp, vs = peer_host(o, 0), peer_host(o, 1), peer_host(o, 2)

        # Lite Peer
        env = common_peer_env(o, lp, o["lp"], o["ops"])
        env += [
            "CORE_VM_ENDPOINT=unix:///host/var/run/docker.sock",
            f"CORE_VM_DOCKER_HOSTCONFIG_NETWORKMODE={NETWORK}",
            f"CORE_PEER_CHAINCODEADDRESS={lp}:{o['lp'] + 1}",
            f"CORE_PEER_CHAINCODELISTENADDRESS=0.0.0.0:{o['lp'] + 1}",
            f'CHAINCODE_AS_A_SERVICE_BUILDER_CONFIG={{"peername":"lp{o["key"]}"}}',
            "CORE_PEER_LITEPEER_ENABLED=true",
            f"CORE_PEER_COMMITTINGPEER_ID={cp}",
            f"CORE_PEER_COMMITTINGPEER_ENDPOINT=dns:///{cp}:{o['cp']}",
            "CORE_PEER_COMMITTINGPEER_TLSCERTPATH=/etc/hyperledger/fabric/cp/tls/ca.crt",
            "CORE_PEER_COMMITTINGPEER_FORWARDCOMMITSTATUSREQUESTS_ENABLED=true",
        ] + kvstore_env(o) + sqldb_env(o)
        s.append(f"""  {lp}:
    container_name: lp.{o['key']}
    image: {IMAGE_PEER}
    restart: on-failure
    labels:
      service: drunix
    environment:
{yaml_env(env)}    volumes:
      - {peer_dir(o, 0)}:/etc/hyperledger/fabric
      - {peer_dir(o, 1)}/tls:/etc/hyperledger/fabric/cp/tls
      - {peer_host(o, 0)}:/var/hyperledger/production
      - ./peercfg:/etc/hyperledger/peercfg
      - {DOCKER_SOCK}:/host/var/run/docker.sock
    working_dir: /root
    command: peer node start
    ports:
      - {o['lp']}:{o['lp']}
      - {o['ops']}:{o['ops']}
    networks:
      - hissa

""")

        # Committing Peer
        env = common_peer_env(o, cp, o["cp"], o["ops"] + 10)
        env += [
            "CORE_VM_ENDPOINT=unix:///host/var/run/docker.sock",
            f"CORE_VM_DOCKER_HOSTCONFIG_NETWORKMODE={NETWORK}",
            f"CORE_PEER_CHAINCODEADDRESS={cp}:{o['cp'] + 1}",
            f"CORE_PEER_CHAINCODELISTENADDRESS=0.0.0.0:{o['cp'] + 1}",
            f'CHAINCODE_AS_A_SERVICE_BUILDER_CONFIG={{"peername":"cp{o["key"]}"}}',
            "CORE_PEER_VSCCSERVICE_ENABLED=true",
            "CORE_PEER_VSCCSERVICE_TLS_ENABLED=true",
            f"CORE_PEER_VSCCSERVICE_INGRESSENDPOINT={cp}",
            f"CORE_PEER_VSCCSERVICE_ENDPOINT={vs}:{o['vs']}",
            "CORE_PEER_VSCCSERVICE_BATCHSIZE=10",
        ] + kvstore_env(o) + sqldb_env(o)
        s.append(f"""  {cp}:
    container_name: cp.{o['key']}
    image: {IMAGE_PEER}
    restart: on-failure
    labels:
      service: drunix
    environment:
{yaml_env(env)}    volumes:
      - {peer_dir(o, 1)}:/etc/hyperledger/fabric
      - {peer_host(o, 1)}:/var/hyperledger/production
      - ./peercfg:/etc/hyperledger/peercfg
      - {DOCKER_SOCK}:/host/var/run/docker.sock
    working_dir: /root
    command: peer node start
    ports:
      - {o['cp']}:{o['cp']}
      - {o['ops'] + 10}:{o['ops'] + 10}
    networks:
      - hissa

""")

        # VSCC validation service (stateless)
        env = [
            "FABRIC_CFG_PATH=/etc/hyperledger/peercfg",
            "FABRIC_LOGGING_SPEC=INFO",
            "CORE_PEER_TLS_ENABLED=true",
            "CORE_PEER_PROFILE_ENABLED=false",
            "CORE_PEER_TLS_CERT_FILE=/etc/hyperledger/fabric/tls/server.crt",
            "CORE_PEER_TLS_KEY_FILE=/etc/hyperledger/fabric/tls/server.key",
            "CORE_PEER_TLS_ROOTCERT_FILE=/etc/hyperledger/fabric/tls/ca.crt",
            f"CORE_PEER_ID={cp}",
            f"CORE_PEER_ADDRESS={vs}:{o['vs']}",
            f"CORE_PEER_LISTENADDRESS=0.0.0.0:{o['vs']}",
            f"CORE_PEER_LOCALMSPID={o['msp']}",
            "CORE_PEER_MSPCONFIGPATH=/etc/hyperledger/fabric/msp",
            "CORE_METRICS_PROVIDER=prometheus",
            'CORE_PEER_VSCCSERVER_CONFIGTXCHANNELNAME="config-tx-channel"',
            'CORE_PEER_VSCCSERVER_CONFIGTXCHANNELTIMEOUT="6s"',
            "CORE_PEER_VALIDATORPOOLSIZE=128",
        ] + kvstore_env(o) + sqldb_env(o)
        s.append(f"""  {vs}:
    container_name: vs.{o['key']}
    image: {IMAGE_VSCC}
    labels:
      service: drunix
    environment:
{yaml_env(env)}    volumes:
      - {peer_dir(o, 1)}:/etc/hyperledger/fabric
      - ./peercfg:/etc/hyperledger/peercfg
    working_dir: /root
    command: vscc node start
    ports:
      - {o['vs']}:{o['vs']}
    networks:
      - hissa

""")

    write("compose.yaml", "".join(s))


# ---------------------------------------------------------------- collections
def gen_collections():
    lenders = sorted(["NbfcMSP", "BankMSP"])
    write("collections.json", json.dumps([{
        "name": f"col-{lenders[0]}-{lenders[1]}",
        "policy": f"OR('{lenders[0]}.member','{lenders[1]}.member')",
        "requiredPeerCount": 0,
        "maxPeerCount": 1,
        "blockToLive": 0,
        "memberOnlyRead": True,
        "memberOnlyWrite": True,
    }], indent=2) + "\n")


if __name__ == "__main__":
    gen_crypto()
    gen_configtx()
    gen_compose()
    gen_collections()
    print("done")
