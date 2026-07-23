# opendart

DART(금융감독원 전자공시) OpenAPI CLI and MCP server.

- **CLI**: `opendart call <op>` — 스크립트·터미널에서 직접 DART 데이터 조회
- **MCP server**: `opendart mcp serve` — Claude Desktop / MCP 클라이언트에 7개 도구 제공
- **corp_code 캐시**: 10만+ 법인(비상장 포함) 이름/종목코드 → corp_code 로컬 검색

API 키 발급: <https://opendart.fss.or.kr> → 인증키 신청

---

## 설치

### 바이너리 직접 빌드

```bash
git clone https://github.com/PARKPARKWOO/dart-cli
cd dart-cli
go build -o opendart .
sudo mv opendart /usr/local/bin/
```

### 크로스 빌드 (Linux / Windows)

```bash
GOOS=linux  GOARCH=amd64 go build -o opendart-linux-amd64 .
GOOS=windows GOARCH=amd64 go build -o opendart-windows-amd64.exe .
```

---

## Quickstart

```bash
# 1. API 키 저장 (stdin으로 전달 — argv 노출 없음)
echo "YOUR_API_KEY" | opendart auth set-key

# 2. corp_code 캐시 초기화 (최초 1회, 쿼터 1건 소모)
opendart call cache.refresh

# 3. 회사 검색
opendart call corp.find -p query=삼성전자

# 4. 재무제표 조회
opendart call fs.full -p corpCode=00126380 -p year=2024

# 4-1. 비상장 외감법인(fs.full이 빈 응답)은 감사보고서 원문 파싱으로
#      핵심 계정(자산·부채·자본·매출·영업이익·순이익, 원 단위 정규화) 추출
opendart call fs.audit -p corpCode=01019166 -p year=2025            # 별도(기본)
opendart call fs.audit -p corpCode=01019166 -p year=2025 -p fsDiv=CFS  # 연결감사보고서

# 4-2. 공시 원문 텍스트 (사업보고서·감사보고서 등 접수번호 기준)
opendart call doc.fetch -p rceptNo=20260410003542

# 5. 예쁘게 출력
opendart call corp.find -p query=쿠팡 --pretty
```

---

## CLI

### `opendart ops` — 전체 오퍼레이션 목록

실제 출력 (`opendart ops --pretty`):

```json
[
  {
    "name": "cache.refresh",
    "key_required": true,
    "summary": "corpCode.xml 재다운로드 (쿼터 1건 소모)"
  },
  {
    "name": "cache.status",
    "key_required": false,
    "summary": "corp_code 캐시 상태 (건수·수집시각·stale)"
  },
  {
    "name": "corp.find",
    "key_required": false,
    "summary": "회사명/종목코드/고유번호로 corp_code 검색 (로컬 캐시, 키 불필요)"
  },
  {
    "name": "corp.profile",
    "key_required": true,
    "summary": "기업개황 (사업자·법인등록번호, 대표자, 업종, 결산월)"
  },
  {
    "name": "doc.fetch",
    "key_required": true,
    "summary": "공시 원문 다운로드·텍스트 추출 (사업보고서·감사보고서 등 전 공시)"
  },
  {
    "name": "filing.list",
    "key_required": true,
    "summary": "공시검색 (기간·유형 필터, 페이지네이션 메타 포함)"
  },
  {
    "name": "fs.audit",
    "key_required": true,
    "summary": "감사보고서 원문에서 핵심 재무계정 추출 (비상장 외감법인용 — fs.full 공백 보완)"
  },
  {
    "name": "fs.full",
    "key_required": true,
    "summary": "단일회사 전체 재무제표 (사업/반기/분기, CFS/OFS)"
  },
  {
    "name": "holder.exec",
    "key_required": true,
    "summary": "임원·주요주주 소유보고"
  },
  {
    "name": "holder.major",
    "key_required": true,
    "summary": "최대주주 현황"
  },
  {
    "name": "holder.majorChg",
    "key_required": true,
    "summary": "최대주주 변동현황"
  },
  {
    "name": "holder.mass",
    "key_required": true,
    "summary": "대량보유 상황보고"
  },
  {
    "name": "report.auditOpinion",
    "key_required": true,
    "summary": "회계감사인 명칭 및 감사의견"
  },
  {
    "name": "report.capIncrease",
    "key_required": true,
    "summary": "증자(감자) 현황"
  },
  {
    "name": "report.dividend",
    "key_required": true,
    "summary": "배당에 관한 사항"
  },
  {
    "name": "report.employees",
    "key_required": true,
    "summary": "직원 현황"
  },
  {
    "name": "report.execPayAll",
    "key_required": true,
    "summary": "이사·감사 전체 보수현황"
  },
  {
    "name": "report.execPayIndividual",
    "key_required": true,
    "summary": "이사·감사 개인별 보수현황"
  },
  {
    "name": "report.execs",
    "key_required": true,
    "summary": "임원 현황"
  },
  {
    "name": "report.minorityHolders",
    "key_required": true,
    "summary": "소액주주 현황"
  },
  {
    "name": "report.otherInvestments",
    "key_required": true,
    "summary": "타법인 출자현황"
  },
  {
    "name": "report.payTop5",
    "key_required": true,
    "summary": "개인별 보수지급 금액 (5억 이상)"
  },
  {
    "name": "report.stockTotal",
    "key_required": true,
    "summary": "주식의 총수 현황"
  },
  {
    "name": "report.treasury",
    "key_required": true,
    "summary": "자기주식 취득·처분 현황"
  }
]
```

### `opendart call <op>` — 오퍼레이션 실행

```bash
# 파라미터: -p key=value (여러 번 사용 가능)
opendart call fs.full -p corpCode=00126380 -p year=2024 --pretty

# JSON 출력 — 스크립트 파이프 가능
opendart call corp.find -p query=005930 | jq '.candidates[0].corp_code'
```

### `opendart sync` — 상장사 전체 일일 로컬 캐시

corpCode 스냅샷에서 `stock_code`를 보유한 법인(2026-07-10 기준 약 4,000곳)의 DART 원본
JSON을 최근 5개 사업연도 범위로 로컬에 유지한다. 회사당 연도형 15개 오퍼레이션 × 5년과
비연도형 3개 오퍼레이션, 총 78개 결과가 대상이다. 실제 대상 수는 `sync status`가 표시한다.

```bash
# 전일까지의 공시 증분을 먼저 반영하고 남은 일일 예산으로 백필
opendart sync run

# 일일 sync API 시도 예산과 캐시 위치 지정
opendart sync run --budget 10000 --cache-dir /path/to/opendart-cache

# API 호출이나 상태 변경 없이 로컬 진행률 확인
opendart sync status --pretty
opendart sync status --cache-dir /path/to/opendart-cache
```

- 기본 예산은 KST 날짜당 18,000회이며 허용 범위는 1~20,000이다. 이 장부는 sync가 시도한
  호출만 세며 같은 키를 사용하는 수동 CLI/MCP 호출은 알 수 없다.
- 쿼터(020), DART 점검(800), 설정 예산 소진은 재개 가능한 정상 중단이다. `sync run`은
  `stop_reason`이 포함된 JSON summary를 출력하고 exit 0으로 끝난다.
- 약 4,000곳이면 전체 콜드스타트는 약 31만 콜로 기본 예산에서 약 18일이 걸린다. 최신
  스냅샷인 Tier 1(회사당 18개)은 약 7.2만 콜로 증분 오버헤드를 제외하면 약 4일이다.
- 매 실행은 KST 기준 전일까지의 공시를 날짜별로 수집한다. 사업보고서와 지분공시가 만든
  갱신 작업은 `pending/`에 먼저 기록되므로 네트워크 오류나 프로세스 종료 뒤에도 재개된다.
- 공시 목록보다 구조화 API 반영이 늦어 pending 결과가 013인 경우, 다음 닫힌 KST 날짜에 한 번
  더 확인한 뒤 최종 empty 체크포인트로 확정한다.
- `sync status`는 API 키를 조회하거나 DART API를 호출하지 않으며 파일도 수정하지 않는다.

기본 루트는 `~/.local/share/opendart-cache`이고 `OPENDART_CACHE_DIR`로 바꿀 수 있다.
명령의 `--cache-dir`가 환경변수보다 우선한다.

```text
~/.local/share/opendart-cache/
├── corp/<corp_code>/<op>/<year>.json   # 연도형 DART 원본 JSON
├── corp/<corp_code>/<op>.json          # 비연도형 DART 원본 JSON
├── corp/<corp_code>/filings.jsonl      # 접수번호로 중복 제거한 공시 타임라인
├── pending/<corp_code>/<op>/<key>.json # 증분/TTL 갱신의 내구성 마커
├── state.json                          # cursor와 sync 쿼터 장부
└── run.lock                            # 중복 실행 방지
```

성공 결과는 DART가 보낸 JSON bytes를 그대로 저장한다. 데이터 없음(013)도
`{"status":"013"}` 파일로 저장하여 같은 대상을 반복 호출하지 않는다. 기존 `opendart call`과
MCP의 정규화 출력 계약은 바뀌지 않는다.

#### macOS launchd 일일 실행

저장소의 installer는 매일 07:30 실행, `RunAtLoad=true`, `/usr/bin/caffeinate -i`가 설정된
사용자 LaunchAgent를 만든다. `--dry-run`과 `--output`은 plist만 생성하며 launchd를 건드리지 않는다.
installer는 지정한 바이너리에서 `opendart sync --help`가 성공하는지도 검증하므로 v0.1.1 같은
구버전을 실수로 등록하지 않는다.

LaunchAgent는 현재 셸의 `OPENDART_API_KEY`, `OPENDART_PROFILE`,
`OPENDART_SECRETS_PASSPHRASE`를 자동 상속하지 않는다. 기본 프로파일의 macOS Keychain에 키를
저장하고 아래 상태를 확인한 뒤 설치하는 구성을 권장한다.

```bash
echo "YOUR_API_KEY" | opendart auth set-key
opendart auth status --pretty
opendart sync --help
```

```bash
# 경로와 XML을 포함한 최종 plist를 stdout으로 검토
./deploy/launchd/install.sh --dry-run --binary "$(command -v opendart)" > /tmp/com.hecto.opendart-sync.plist
plutil -lint /tmp/com.hecto.opendart-sync.plist

# 명시적으로 요청할 때만 기존 agent를 교체하고 bootstrap
./deploy/launchd/install.sh install --binary "$(command -v opendart)"
```

label은 `com.hecto.opendart-sync`이며 로그는 기본적으로
`~/.local/state/opendart/logs/daily-sync.{stdout,stderr}.log`에 기록된다.
`RunAtLoad=true`이므로 `install`의 bootstrap 직후 첫 sync가 바로 시작되어 일일 예산을 사용할 수
있다. 로그는 자동 회전하지 않으므로 운영 환경의 정기 로그 정리 정책에 포함해야 한다.

---

## MCP 서버

Claude Desktop 또는 MCP 지원 클라이언트에 등록:

```bash
claude mcp add opendart -- /usr/local/bin/opendart mcp serve
```

제공 도구 7종:

| 도구 | 설명 |
|------|------|
| `resolve_corp` | 회사명/종목코드 → corp_code 검색 (candidates 배열 반환) |
| `get_company` | 기업개황 (사업자번호, 대표자, 업종, 결산월) |
| `get_financials` | 전체 재무제표 (매출·영업이익·자산 등 전 계정) |
| `list_filings` | 공시검색 (기간·유형 필터) |
| `get_ownership` | 지배구조 (최대주주/변동/임원/대량보유) |
| `opendart_ops` | 전체 오퍼레이션 목록 조회 |
| `opendart_call` | 레지스트리 오퍼레이션 직접 호출 (escape hatch) |

---

## 환경변수

| 변수 | 기본값 | 설명 |
|------|--------|------|
| `OPENDART_API_KEY` | — | DART 인증키 (우선순위 최상위) |
| `OPENDART_API_BASE` | `https://opendart.fss.or.kr/api` | API 기본 URL |
| `OPENDART_PROFILE` | `default` | config 프로파일 이름 |
| `OPENDART_CONFIG_DIR` | `~/.config/opendart` | config 파일 위치 |
| `OPENDART_STATE_DIR` | `~/.local/state/opendart` | corp_code 캐시 위치 |
| `OPENDART_CACHE_DIR` | `~/.local/share/opendart-cache` | 상장사 일일 sync 결과·상태·pending 루트 |
| `OPENDART_SECRETS_PASSPHRASE` | — | 암호화 파일 시크릿 스토어 패스프레이즈 |
| `OPENDART_INSECURE_STORE` | `0` | `1`로 설정 시 평문 파일 스토어 허용 |
| `OPENDART_SMOKE` | — | `1`로 설정 시 smoke 테스트 실행 (실 API 호출) |

---

## 쿼터·에러

DART API는 HTTP 200에 에러를 담는다. `status` 필드가 진실:

| status | 의미 |
|--------|------|
| `000` | 정상 |
| `013` | 데이터 없음 (에러 아님 — 빈 결과 반환) |
| `020` | 쿼터 초과 |
| `010/011/012/014/901` | 인증키·계정 오류 |
| `021` | 100사 한도 초과 |
| `100` | 파라미터 오류 |
| `101` | 부적절한 접근 |
| `800` | 시스템 점검 중 |
| `900` | 정의되지 않은 일시 오류 (sync는 1회 재시도) |

### exit code

| code | 원인 |
|------|------|
| `0` | 성공 (빈 결과 포함, sync의 예산·020·800 정상 중단 포함) |
| `1` | API 오류 |
| `2` | 키 오류 |
| `3` | 사용 오류 (잘못된 파라미터 등) |
| `4` | 일반 `call`의 쿼터 초과 (status 020) |

`sync run`은 020/800/설정 예산 소진을 재개 가능한 정상 중단으로 취급해 JSON의
`stop_reason`에 남기고 exit 0으로 종료한다. 일반 `opendart call`의 020은 exit 4다.

---

## 보안 모델

- **키 저장 3백엔드**: macOS Keychain / 암호화 파일(AES-256-GCM) / 평문 파일(명시적 opt-in)
- **config에 시크릿 금지**: `crtfc_key`/`api_key`가 config 파일에 있으면 거부
- **URL redaction**: `crtfc_key` 쿼리 파라미터는 모든 에러·로그에서 자동 마스킹
- **argv 금지**: API 키는 stdin/환경변수/키체인으로만 전달 (프로세스 리스트 노출 방지)

### MCP/CLI 벤치마크 격리

토큰 벤치마크는 운영 바이너리의 `OPENDART_API_BASE`를 replay 서버로 돌리지 않는다.
별도 host-only fixture broker, root gateway, 물리적으로 분리된 CLI/MCP frontend가
검증된 Unix socket 경로로 같은 Operation Registry를 호출한다. 운영 `opendart`에는
fixture를 켜는 명령이나 환경변수가 없다. fixture 형식, 빌드 및 격리 규칙은
[benchmark/README.md](benchmark/README.md)를 참조한다.

---

## 스모크 테스트 (v1 인수 기준)

실 DART API에 대한 end-to-end 검증. **쿼터를 소모**하므로 게이트 필수:

```bash
export OPENDART_API_KEY=your_key
export OPENDART_SMOKE=1
go test -tags smoke ./smoke/ -count=1 -v

# 일일 sync만 격리 검증: corpCode refresh 2회 + 실제 데이터 최대 6회
go test -tags smoke ./smoke/ -run '^TestSmokeDailySyncIsolated$' -count=1 -v
```

테스트 함수:

- `TestSmokeCacheRefresh` — corpCode.xml 다운로드 및 10만+ 레코드 확인
- `TestSmokeCoupangScenario` — 비상장 쿠팡(주) 검색·개황·재무·최대주주 (v1 팩트시트 시나리오)
- `TestSmokeSamsungListedPath` — 종목코드 005930 검색·2024 재무제표·배당 데이터 (DS002 경로 검증)
- `TestSmokeDailySyncIsolated` — 삼성전자·SK하이닉스의 temp cache에서 제한된 6개 target을
  채우고, 재실행 시 같은 target을 다시 호출하지 않는지 검증
