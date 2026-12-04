const DEFAULT_BASE_URL='https://bce.wxnext.top'

export function siteBaseUrl():string{
  if(typeof window!=='undefined'&&window.location?.origin&&/^https?:\/\//.test(window.location.origin)){
    return window.location.origin
  }
  return DEFAULT_BASE_URL
}

export function buildMcpConfig(baseUrl=siteBaseUrl()):string{
  return `{
  "mcpServers": {
    "bce": {
      "command": "npx",
      "args": [
        "-y",
        "bce-tool",
        "--base-url",
        "${baseUrl}",
        "--token",
        "bce_..."
      ]
    }
  }
}`
}

export const mcpConfig=buildMcpConfig()


