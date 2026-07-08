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
    "name": "filing.list",
    "key_required": true,
    "summary": "공시검색 (기간·유형 필터, 페이지네이션 메타 포함)"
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
| `010/011/012/014` | 인증키 오류 |
| `021` | 100사 한도 초과 |
| `100` | 파라미터 오류 |
| `800` | 시스템 점검 중 |

### exit code

| code | 원인 |
|------|------|
| `0` | 성공 (빈 결과 포함) |
| `1` | API 오류 |
| `2` | 키 오류 |
| `3` | 사용 오류 (잘못된 파라미터 등) |
| `4` | 쿼터 초과 (status 020) |

---

## 보안 모델

- **키 저장 3백엔드**: macOS Keychain / 암호화 파일(AES-256-GCM) / 평문 파일(명시적 opt-in)
- **config에 시크릿 금지**: `crtfc_key`/`api_key`가 config 파일에 있으면 거부
- **URL redaction**: `crtfc_key` 쿼리 파라미터는 모든 에러·로그에서 자동 마스킹
- **argv 금지**: API 키는 stdin/환경변수/키체인으로만 전달 (프로세스 리스트 노출 방지)

---

## 스모크 테스트 (v1 인수 기준)

실 DART API에 대한 end-to-end 검증. **쿼터를 소모**하므로 게이트 필수:

```bash
export OPENDART_API_KEY=your_key
export OPENDART_SMOKE=1
go test -tags smoke ./smoke/ -v
```

테스트 함수:

- `TestSmokeCacheRefresh` — corpCode.xml 다운로드 및 10만+ 레코드 확인
- `TestSmokeCoupangScenario` — 비상장 쿠팡(주) 검색·개황·재무·최대주주 (v1 팩트시트 시나리오)
- `TestSmokeSamsungListedPath` — 종목코드 005930 검색·2024 재무제표·배당 데이터 (DS002 경로 검증)
