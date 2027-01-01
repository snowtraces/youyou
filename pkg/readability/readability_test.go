package readability

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestParseHTML_ExtractsArticleAndRemovesChrome(t *testing.T) {
	raw := `<!doctype html>
<html>
<head>
  <title>深入理解网页正文抽取 - 技术博客</title>
  <meta property="og:site_name" content="技术博客" />
  <meta name="author" content="张三" />
  <meta name="description" content="介绍基于启发式评分与链接密度的正文抽取算法。" />
  <style>.hidden { display:none; }</style>
</head>
<body>
  <header class="site-header">
    <nav class="main-nav">
      <a href="/home">首页</a>
      <a href="/news">新闻</a>
      <a href="/about">关于我们</a>
    </nav>
  </header>

  <div class="layout">
    <aside class="sidebar">
      <div class="widget">
        <h3>热门推荐</h3>
        <ul>
          <li><a href="/hot1">热门文章一：某某框架发布</a></li>
          <li><a href="/hot2">热门文章二：性能优化指南</a></li>
          <li><a href="/hot3">热门文章三：数据库调优</a></li>
        </ul>
      </div>
    </aside>

    <main>
      <article class="post-content">
        <h1>深入理解网页正文抽取</h1>
        <p>网页抓取之后，直接提取纯文本往往会混入大量导航栏、侧边栏、页脚版权以及广告推荐等内容，这些噪音会显著降低下游检索与大模型处理的信噪比。</p>
        <p>Mozilla Readability 的核心思路非常经典：先根据标签与 class/id 剔除明显不可能是正文的节点，再对文本块按长度、逗号数量和祖先权重打分，最后用链接密度压制导航和推荐列表的得分。</p>
        <p>在实际工程中，还可以配合前置 DOM 剪枝、跨页面模板去重以及相对链接补全，做到低成本、高吞吐且结构干净的正文提取效果。</p>
        <p>参考链接：<a href="/docs/readability">官方文档</a></p>
        <div style="display:none">这是一段隐藏的SEO堆砌文字不应该被提取出来。</div>
        <script>console.log("should be removed")</script>
      </article>
      <div class="related-links">
        <ul>
          <li><a href="/r1">相关阅读一</a></li>
          <li><a href="/r2">相关阅读二</a></li>
          <li><a href="/r3">相关阅读三</a></li>
        </ul>
      </div>
    </main>

    <div class="comments">
      <p>网友评论：写得很清楚，非常感谢分享这段实现思路，期待后续更新更多内容。</p>
    </div>
  </div>

  <footer class="site-footer">
    <p>版权所有 © 2027 技术博客 保留所有权利</p>
  </footer>
</body>
</html>`

	art, err := ParseHTML(raw, Options{
		BaseURL:       "https://example.com/blog/post-1",
		CharThreshold: 100,
	})
	if err != nil {
		t.Fatalf("ParseHTML failed: %v", err)
	}

	if art.Title != "深入理解网页正文抽取" {
		t.Errorf("unexpected title: %q", art.Title)
	}
	if art.SiteName != "技术博客" {
		t.Errorf("unexpected siteName: %q", art.SiteName)
	}
	if art.Byline != "张三" {
		t.Errorf("unexpected byline: %q", art.Byline)
	}
	if art.Excerpt != "介绍基于启发式评分与链接密度的正文抽取算法。" {
		t.Errorf("unexpected excerpt: %q", art.Excerpt)
	}

	mustContain := []string{
		"深入理解网页正文抽取",
		"Mozilla Readability 的核心思路非常经典",
		"配合前置 DOM 剪枝",
	}
	for _, want := range mustContain {
		if !strings.Contains(art.TextContent, want) {
			t.Errorf("expected TextContent to contain %q, got:\n%s", want, art.TextContent)
		}
	}

	mustExclude := []string{
		"关于我们",
		"热门推荐",
		"热门文章一",
		"相关阅读一",
		"网友评论",
		"版权所有",
		"隐藏的SEO",
		"console.log",
	}
	for _, bad := range mustExclude {
		if strings.Contains(art.TextContent, bad) {
			t.Errorf("expected TextContent NOT to contain %q, got:\n%s", bad, art.TextContent)
		}
	}

	if !strings.Contains(art.Content, `href="https://example.com/docs/readability"`) {
		t.Errorf("expected relative link to be resolved, got Content:\n%s", art.Content)
	}
	if art.Length <= 0 {
		t.Errorf("expected positive Length, got %d", art.Length)
	}
}

func TestParseHTML_LenientFallback(t *testing.T) {
	// Container has an "extra" class that strict pass prunes as unlikely.
	raw := `<html><head><title>Short Note</title></head><body>
		<div class="extra-box">
			<p>This is a concise product announcement with useful details, dates, and updates for our users.</p>
		</div>
	</body></html>`

	art, err := ParseHTML(raw, Options{CharThreshold: 500})
	if err != nil {
		t.Fatalf("ParseHTML failed: %v", err)
	}
	if !strings.Contains(art.TextContent, "concise product announcement") {
		t.Errorf("expected fallback pass to recover content, got %q", art.TextContent)
	}
}

func TestParseHTML_CleansHighLinkDensityList(t *testing.T) {
	raw := `<html><body>
		<article>
			<p>这是一篇正式的新闻报道，介绍了今年行业内的主要技术进展，以及各个团队在工程实践上的经验总结和落地效果。</p>
			<p>专家指出，在构建数据管道时，将规则剪枝与启发式评分结合起来，能够在性能和准确率之间取得很好的平衡。</p>
			<ul class="more-links">
				<li><a href="/1">延伸阅读一</a></li>
				<li><a href="/2">延伸阅读二</a></li>
				<li><a href="/3">延伸阅读三</a></li>
			</ul>
		</article>
	</body></html>`

	art, err := ParseHTML(raw, Options{CharThreshold: 50})
	if err != nil {
		t.Fatalf("ParseHTML failed: %v", err)
	}
	if !strings.Contains(art.TextContent, "这是一篇正式的新闻报道") {
		t.Errorf("missing article content: %q", art.TextContent)
	}
	if strings.Contains(art.TextContent, "延伸阅读一") {
		t.Errorf("expected high link-density list to be removed, got:\n%s", art.TextContent)
	}
}

func TestFromNode_DoesNotMutateInput(t *testing.T) {
	raw := `<html><body><script>var x=1;</script><article><p>Hello world, this is a test article with enough length to be scored properly by the parser.</p></article></body></html>`
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("html.Parse failed: %v", err)
	}
	if _, err := FromNode(doc); err != nil {
		t.Fatalf("FromNode failed: %v", err)
	}
	if findElement(doc, "script") == nil {
		t.Errorf("expected original doc to remain unmutated (script node still present)")
	}
}

func TestParse_NilInputs(t *testing.T) {
	if _, err := Parse(nil); err == nil {
		t.Errorf("expected error for nil reader")
	}
	if _, err := FromNode(nil); err == nil {
		t.Errorf("expected error for nil node")
	}
}
