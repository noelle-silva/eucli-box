> 归属：[AI 工具区](../README.md)

# web_search

`web_search` 是 e-b 工具调用系统使用的统一网络搜索工具。

它接收一个搜索查询，选择一个已启用的搜索 Provider，发起一次 HTTP 搜索请求，并把不同 Provider 的响应归一化为稳定的 Markdown 和 metadata。

## 工具定位

`web_search` 只负责一次网络搜索动作。

它适合用于查询即时信息、事实核验、公开资料检索、知乎问答与文章检索，以及按 Provider 能力做垂直搜索。

它不负责网页长文本抽取、不做搜索结果缓存、不做多轮研究编排、不做 LLM 总结，也不保存 API Key。

## 根系边界

这个工具只培育几个基础根动作：

- 读取工具输入。
- 读取运行时配置。
- 校验并选择 Provider。
- 复用 `network-request-system` 发起 HTTP 请求。
- 将 Provider 响应归一化为搜索结果。
- 输出 e-b 工具协议需要的 JSON 结果。

复杂搜索工作流由工具调用链组合涌现，不在工具内预设新的“搜索管理器”。

## Provider

当前支持的 Provider id：

- `tavily`
- `anysearch`
- `zhihu`

默认 Provider：

- `anysearch`

Tavily 需要 API Key，可通过工具用户配置 `tavilyApiKey` 或环境变量 `TAVILY_API_KEY` 提供。

AnySearch 支持匿名访问，但匿名访问限额较低；需要高限额时通过工具用户配置 `anysearchApiKey` 或环境变量 `ANYSEARCH_API_KEY` 提供。

Zhihu 使用知乎开放平台接口，需要 Access Secret，可通过工具用户配置 `zhihuAccessSecret` 或环境变量 `ZHIHU_ACCESS_SECRET` 提供；接口基础地址与路径统一在 `config.json` 中声明。

## 输入参数

必填参数：

- `query`：搜索查询。

通用可选参数：

- `provider`：`tavily`、`anysearch` 或 `zhihu`。
- `maxResults`：返回结果数。Tavily 上限 20，AnySearch 上限 100，Zhihu 站内搜索（`zhihu_search`）上限 10、全局搜索（`global_search`）上限 20。
- `timeoutMs`：请求超时时间，单位毫秒。
- `maxOutputChars`：Markdown 输出最大字符数。
- `includeContent`：是否在 Markdown 中包含 Provider 返回的较长正文。
- `description`：简短说明这次搜索的原因。

Tavily 可选参数：

- `searchDepth`：`ultra-fast`、`fast`、`basic`、`advanced`。
- `topic`：`general`、`news`、`finance`。
- `includeAnswer`
- `includeImages`
- `includeImageDescriptions`
- `includeRawContent`：`text` 或 `markdown`。
- `country`
- `timeRange`：`day`、`week`、`month`、`year`、`d`、`w`、`m`、`y`。
- `startDate`
- `endDate`

AnySearch 可选参数：

- `domain`
- `tag`
- `contentTypes`
- `zone`：`cn` 或 `intl`。
- `language`
- `params`

Zhihu 可选参数：

- `zhihuSearchType`：`zhihu_search`（站内内容搜索，默认）或 `global_search`（知乎全局搜索）；也接受 `zhihu`、`site`、`global`、`all` 等别名，并可在用户配置中设置默认值。

## 输出结果

工具返回 Markdown `content` 和结构化 metadata：

- `provider`
- `query`
- `resultsCount`
- `statusCode`
- `durationMs`
- `maxResults`
- `maxOutputChars`
- `truncated`
- `providerMetadata`：Provider 返回的 metadata。选择 `zhihu` 时包含 `searchType`、`code`、`apiMessage`、`sources` 与 `items`（站内结果附带点赞数与评论数）。

判断搜索是否成功时，优先看工具状态。

`status == success` 表示 Provider 请求成功且响应已完成归一化。

## AI 调用提示词

当你需要联网搜索公开信息或知乎内容时，使用 `web_search`。

通过模型自带工具调用通道传入参数，例如：

```json
{
  "provider": "anysearch",
  "query": "Go 1.22 release notes",
  "maxResults": 5,
  "domain": "code",
  "tag": "code.doc",
  "description": "查询 Go 版本说明"
}
```

查询知乎站内或全局内容：

```json
{
  "provider": "zhihu",
  "query": "AI Agent 应用实践",
  "zhihuSearchType": "zhihu_search",
  "maxResults": 5,
  "description": "查询知乎站内讨论"
}
```

Provider 选择建议：

- 需要 Tavily 的高级网页搜索能力时使用 `tavily`。
- 需要 AnySearch 的统一搜索、垂直域和匿名访问能力时使用 `anysearch`。
- 需要查询知乎问答、文章或知乎关联内容时使用 `zhihu`（站内用 `zhihu_search`，更广范围用 `global_search`）。

结果处理建议：

- `status == success` 时读取 Markdown 搜索结果。
- 如果 `truncated == true`，说明输出被截断，只能看到部分结果。
- API Key 与 Access Secret 不要放进 prompt，请通过工具用户配置或环境变量配置。
