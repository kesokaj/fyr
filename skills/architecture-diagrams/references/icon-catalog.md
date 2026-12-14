# Verified Draw.io Icon Catalog

Every icon ID in `references/icon-catalog.json` was extracted directly from upstream `jgraph/drawio` (`Apache-2.0`, commit pinned in `icon-catalog.json#meta.source_commit`). **Never invent `mxgraph.gcp2.<service>` names** (Draw.io's `mxgraph.gcp2` namespace does NOT contain `cloud_run`, `cloud_build`, or `artifact_registry` — those render as blank boxes!).

Always search the catalog first:

```bash
python3 <SKILL_DIR>/scripts/drawio_icons.py search "kubernetes"
python3 <SKILL_DIR>/scripts/drawio_icons.py list gcp
python3 <SKILL_DIR>/scripts/drawio_icons.py card gcp:cloud_load_balancing --id card_lb --title "Cloud Load Balancing"
```

## Provider Priority Order

1. **`gcp:<slug>` (Preferred for GCP services — 48 modern multi-tone official SVGs):** Expands via `drawio_icons.py resolve` to Draw.io's official `shape=image;image=data:image/svg+xml,...` icons (identical to Google Cloud Architecture Center diagrams, renders offline in every Draw.io viewer and SVG previewer).
2. **`gcp3:<slug>` (Preferred lightweight 2026 Google Cloud stencils — 19 core products + 26 category glyphs):** Expands to `shape=mxgraph.gcp3.<slug>;fillColor=#4285F4;`. Use for Vertex AI, AlloyDB, Spanner, Cloud Run, GKE, or clean grey/blue category badges (`devops`, `networking`, `observability`, `securityidentity`, `agents`, `databases`, `containers`, `storage`).
3. **`gcp2:<slug>` (48 structural & generic user/device stencils):** Actors, devices, and generic components (`users`, `laptop`, `desktop`, `desktop_and_mobile`, `phone`, `mobile_devices`, `application`, `database`, `storage`, `gateway_icon`, `list`, `stream`, `report`, `external_data_center`, `external_data_resource`, `doubleRect`).
4. **`k8s:<slug>` (39 Kubernetes icons):** Expands to `shape=mxgraph.kubernetes.icon2;prIcon=<slug>;fillColor=#326CE5;strokeColor=#FFFFFF;`.
5. **`aws4:<slug>` (329 AWS4 resource icons + 577 direct shapes):** Expands to `shape=mxgraph.aws4.resourceIcon;resIcon=mxgraph.aws4.<slug>;`. Always wrap inside a white Google Product Card!
6. **`azure2:<slug>` (704 Azure2 SVG paths):** Expands to `image;aspect=fixed;html=1;image=img/lib/azure2/<category>/<Name>.svg;`. Always wrap inside a white Google Product Card!
7. **`cisco19:<slug>` (149 Cisco/Network icons + 38 direct shapes):** Expands to `shape=mxgraph.cisco19.rect;prIcon=<slug>;`. Ideal for on-prem networks, routers, switches, firewalls, and load balancers.

## Curated Quick Reference

### Google Cloud — Modern Multi-Tone SVGs (`icon=gcp:<slug>`)

| Category | Verified `gcp:` Slugs |
|---|---|
| Compute & Serverless | `cloud_run`, `kubernetes_engine`, `compute_engine`, `cloud_functions`, `app_engine`, `anthos_clusters` |
| CI/CD & Orchestration | `cloud_build`, `artifact_registry`, `deployment_manager`, `cloud_scheduler`, `cloud_tasks` |
| Networking & Edge | `cloud_load_balancing`, `cloud_armor`, `virtual_private_cloud`, `cloud_nat`, `cloud_dns`, `cloud_cdn`, `cloud_firewall_rules`, `cloud_router`, `cloud_vpn`, `cloud_interconnect`, `anthos_service_mesh` |
| Databases & Storage | `cloud_sql`, `alloydb`, `cloud_spanner`, `firestore`, `memorystore`, `cloud_bigtable`, `cloud_storage`, `persistent_disk`, `filestore` |
| Data & Messaging | `bigquery`, `pub_sub`, `dataflow`, `dataproc`, `cloud_composer`, `data_catalog` |
| Operations & Observability | `cloud_logging`, `cloud_monitoring`, `trace`, `error_reporting` |
| Security & API | `iam`, `key_management_service`, `identity_aware_proxy`, `beyondcorp`, `security_command_center`, `apigee_api_platform`, `cloud_endpoints` |

### Google Cloud — 2026 Native Stencils (`icon=gcp3:<slug>` / `shape=mxgraph.gcp3.<slug>`)

- **Core products:** `aihypercomputer`, `alloydb`, `anthos`, `apigee`, `bigquery`, `cloudrun`, `cloudspanner`, `cloudsql`, `cloud_storage`, `computeengine`, `distributedcloud`, `gke`, `hyperdisk`, `looker`, `mandiant`, `securitycommandcenter`, `secops`, `threatintelligence`, `vertexai`
- **Category glyphs (great for generic cloud concepts in Google style):** `agents`, `aimachinelearning`, `businessintelligence`, `collaboration`, `compute`, `containers`, `dataanalytics`, `databases`, `developer_tools`, `devops`, `hybridmulticloud`, `integrationservices`, `managementtools`, `mapsgeospatial`, `marketplace`, `mediaservices`, `migration`, `mixedreality`, `networking`, `observability`, `operations`, `securityidentity`, `serverlesscomputing`, `storage`, `webmobile`, `web3`

### Generic Users, Devices & Systems (`icon=gcp2:<slug>` / `shape=mxgraph.gcp2.<slug>`)

`users`, `laptop`, `desktop`, `desktop_and_mobile`, `phone`, `mobile_devices`, `application`, `database`, `storage`, `gateway_icon`, `list`, `stream`, `report`, `payment`, `retail`, `external_data_center`, `external_data_resource`, `compute_engine_icon`, `check`, `search`

### Kubernetes (`icon=k8s:<slug>` / `shape=mxgraph.kubernetes.icon2;prIcon=<slug>`)

`pod`, `svc`, `deploy`, `ing`, `ns`, `node`, `cm`, `secret`, `pv`, `pvc`, `sts`, `ds`, `job`, `cronjob`, `hpa`, `netpol`, `sa`, `role`, `c_role`, `rb`, `crb`, `crd`, `control_plane`, `api`, `etcd`, `sched`, `kubelet`, `k_proxy`, `vol`, `ep`, `rs`, `sc`, `quota`, `limits`, `group`, `user`

### AWS4 (`icon=aws4:<slug>` / `resIcon=mxgraph.aws4.<slug>`)

Top verified slugs (329 total in `icon-catalog.json`):
- Compute: `ec2`, `lambda`, `fargate`, `ecs`, `eks`, `app_runner`, `batch`, `elastic_beanstalk`
- Networking: `vpc`, `api_gateway`, `cloudfront`, `route_53`, `elastic_load_balancing`, `waf`, `shield`, `transit_gateway`, `direct_connect`
- Storage & DB: `s3`, `elastic_block_store`, `elastic_file_system`, `rds`, `aurora`, `dynamodb`, `elasticache`, `redshift`, `opensearch_dashboards`
- Messaging & DevOps: `sqs`, `sns`, `eventbridge`, `kinesis`, `step_functions`, `codebuild`, `codepipeline`, `ecr`, `cloudwatch_2`, `identity_access_management_iam_roles_anywhere`, `key_management_service`, `secrets_manager`, `cognito`, `bedrock`

### Azure2 (`icon=azure2:<slug>` / `image=img/lib/azure2/...`)

704 verified paths in `icon-catalog.json` — search by service name (`drawio_icons.py search "azure kubernetes"`):
- Examples: `img/lib/azure2/containers/Kubernetes_Services.svg`, `img/lib/azure2/compute/Container_Instances.svg`, `img/lib/azure2/compute/Function_Apps.svg`, `img/lib/azure2/databases/Azure_Database_PostgreSQL_Server.svg`, `img/lib/azure2/storage/Storage_Accounts.svg`, `img/lib/azure2/networking/Application_Gateways.svg`, `img/lib/azure2/security/Key_Vaults.svg`, `img/lib/azure2/integration/Service_Bus.svg`

### Cisco / On-Prem Networking (`icon=cisco19:<slug>`)

149 verified `prIcon` values and 38 direct shapes in `icon-catalog.json` — e.g., `router`, `firewall`, `l2_switch`, `l3_switch`, `load_balancer`, `blade_server`, `server2`, `database_relational`, `dns_server2`, `vpn_concentrator`, `wireless_lan_controller`, `web_application_firewall`, `secure_router`, `nexus_9300`.
