package fake

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/tui"
)

// sample is a hand-written paper used by the demo (titles from the mockups
// of docs/TUI.md §9).
type sample struct {
	title, oneLiner, cat string
	tags                 []string // suggested tags
	feeds                []string
}

var samples = []sample{
	{"Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval", "чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения", "cs.CL", []string{"rag", "chunking", "beir"}, []string{"rag"}},
	{"Sparse MoE Routing with Entropy Balancing", "роутинг по энтропии снижает дисбаланс экспертов в 3 раза", "cs.LG", []string{"mixture-of-experts", "moe"}, []string{"ml", "moe"}},
	{"RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation", "бенчмарк из 12k вопросов, где RAG-системы теряют 20 пунктов", "cs.IR", []string{"rag", "eval", "retrieval-augmented-generation"}, []string{"rag"}},
	{"Ring Attention Revisited", "кольцевое внимание масштабируется до 4M токенов на 64 GPU", "cs.CL", []string{"long-context", "long-ctx"}, []string{"rag", "ml"}},
	{"Self-Routing Agents for Multi-Retriever Question Answering", "агент сам выбирает retriever; +7 EM на HotpotQA", "cs.CL", []string{"rag", "agents", "long-context", "retrieval-augmented-generation"}, []string{"rag"}},
	{"On Generalization of Sparse Mixture Models", "теория; полезно, только если занимаетесь PAC-Bayes", "stat.ML", []string{"theory", "moe"}, []string{"ml"}},
	{"Judging the Judges: LLM Relevance Labels vs Human Assessors", "LLM-разметка совпадает с асессорами в 86% случаев", "cs.IR", []string{"eval", "beir"}, []string{"rag"}},
	{"Expert Merging Without Retraining", "слияние экспертов MoE без дообучения теряет 1% качества", "cs.LG", []string{"moe", "mixture-of-experts"}, []string{"ml", "moe"}},
	{"Tokenizer-Free Language Models at Scale", "байтовая модель 1B догоняет BPE при вдвое большем бюджете", "cs.CL", []string{"tokenization"}, []string{"rag"}},
	{"Semantic Chunk Boundaries for Long Documents", "границы чанков по семантике дают +2 Recall@10", "cs.IR", []string{"chunking", "rag", "retrieval-augmented-generation"}, []string{"rag"}},
	{"Hierarchical Chunk Graphs", "иерархия чанков вместо плоского индекса для длинных PDF", "cs.IR", []string{"chunking", "rag"}, []string{"rag"}},
	{"Sparse-Dense Fusion Revisited", "простая RRF-смесь BM25 и dense не уступает обучаемой", "cs.IR", []string{"beir", "rag"}, []string{"rag"}},
	{"Long-Context Embedders for RAG", "сравнивают 9 энкодеров с окном 8k+ на длинных документах", "cs.CL", []string{"long-context", "rag", "retrieval-augmented-generation"}, []string{"rag"}},
	{"FlashDecoding-3: Fast Decoding of Long Contexts", "декодинг длинных контекстов в 2.4 раза быстрее на H100", "cs.LG", []string{"long-context"}, []string{"ml"}},
	{"Contrastive Pretraining of Scientific Retrievers", "предобучение на цитатах arXiv даёт +5 nDCG на SciDocs", "cs.IR", []string{"rag", "beir"}, []string{"rag"}},
	{"Calibrated Uncertainty for Retrieval-Augmented Answers", "калибровка уверенности снижает галлюцинации на 30%", "cs.CL", []string{"rag", "eval"}, []string{"rag"}},
	{"Mixture of Depths for Efficient Transformers", "токены пропускают слои; −40% FLOPs при той же перплексии", "cs.LG", []string{"moe"}, []string{"ml"}},
	{"Benchmarking Russian Retrieval Models", "первый открытый бенчмарк поиска на русском, 14 задач", "cs.CL", []string{"eval", "benchmark"}, []string{"rag", "nlp-ru"}},
	{"Query Rewriting with Small Language Models", "модель 1B переписывает запросы не хуже GPT-4 для BM25", "cs.IR", []string{"rag"}, []string{"rag"}},
	{"Scaling Laws for Sparse Experts", "законы масштабирования MoE: оптимум — 64 эксперта", "cs.LG", []string{"moe", "theory"}, []string{"ml", "moe"}},
	{"A Survey of Agentic Retrieval", "обзор 120 работ по агентному поиску с таксономией", "cs.AI", []string{"agents", "rag", "survey"}, []string{"rag"}},
	{"Differentiable Search Indexes at Web Scale", "DSI на 100M документов всё ещё уступает dense", "cs.IR", []string{"rag"}, []string{"rag"}},
	{"Lattice Field Theory with Normalizing Flows", "потоки ускоряют сэмплирование решёточных полей в 10 раз", "physics.comp-ph", []string{"physics"}, []string{"ml"}},
	{"Retrieval Heads in Long-Context Transformers", "5% голов внимания отвечают за извлечение из контекста", "cs.CL", []string{"long-context", "interpretability"}, []string{"rag", "ml"}},
	{"Chunking Matters: A Study of Segmentation for RAG", "систематически сравнивают 9 стратегий чанкинга", "cs.CL", []string{"chunking", "rag", "eval"}, []string{"rag"}},
}

// about are the summary v2 fields topic, kind, level and prerequisites.
// Level 0 with an empty topic is a summary made before v2.
type about struct {
	topic, kind string
	level       int
	prereq      []string
}

// sampleAbout parallels samples; two of them are old (pre-v2) summaries.
var sampleAbout = []about{
	{"позднее чанкирование для dense-поиска", model.KindMethod, 3, []string{"dense retrieval", "эмбеддинги токенов", "nDCG"}},
	{"балансировка роутинга в sparse MoE", model.KindMethod, 4, []string{"mixture-of-experts", "роутинг", "энтропия"}},
	{"бенчмарк сложных вопросов для RAG", model.KindBenchmark, 2, []string{"RAG", "exact match"}},
	{"кольцевое внимание для длинного контекста", model.KindSystem, 4, []string{"attention", "tensor parallelism", "GPU-кластеры"}},
	{"агенты выбирают retriever в QA", model.KindMethod, 3, []string{"RAG", "LLM-агенты", "HotpotQA"}},
	{"обобщение разреженных смесей моделей", model.KindTheory, 5, []string{"PAC-Bayes", "mixture-of-experts", "теория обучения"}},
	{"LLM-разметка релевантности против асессоров", model.KindBenchmark, 2, []string{"оценка поиска", "LLM-as-judge"}},
	{"", "", 0, nil},
	{"языковые модели без токенизатора", model.KindMethod, 3, []string{"BPE", "байтовые модели", "законы масштабирования"}},
	{"семантические границы чанков", model.KindMethod, 2, []string{"RAG", "Recall@k"}},
	{"иерархический граф чанков", model.KindSystem, 3, []string{"RAG", "векторные индексы"}},
	{"смесь BM25 и dense через RRF", model.KindBenchmark, 2, []string{"BM25", "dense retrieval", "RRF"}},
	{"энкодеры длинного контекста для RAG", model.KindBenchmark, 2, []string{"эмбеддинги", "RAG"}},
	{"быстрый декодинг длинных контекстов", model.KindSystem, 4, []string{"KV-кэш", "CUDA", "attention"}},
	{"предобучение научных retriever'ов", model.KindMethod, 3, []string{"контрастивное обучение", "SciDocs"}},
	{"", "", 0, nil},
	{"пропуск слоёв в трансформерах", model.KindMethod, 3, []string{"трансформеры", "FLOPs", "перплексия"}},
	{"бенчмарк поиска на русском", model.KindBenchmark, 1, []string{"информационный поиск"}},
	{"переписывание запросов малой моделью", model.KindMethod, 2, []string{"BM25", "query rewriting"}},
	{"законы масштабирования sparse-экспертов", model.KindTheory, 4, []string{"законы масштабирования", "mixture-of-experts"}},
	{"обзор агентного поиска", model.KindSurvey, 1, []string{"RAG", "LLM-агенты"}},
	{"дифференцируемые поисковые индексы", model.KindPosition, 3, []string{"DSI", "seq2seq", "dense retrieval"}},
	{"нормализующие потоки в решёточной теории", model.KindMethod, 5, []string{"решёточная КТП", "нормализующие потоки", "MCMC"}},
	{"головы извлечения в трансформерах", model.KindMethod, 4, []string{"attention", "интерпретируемость"}},
	{"сравнение стратегий чанкинга для RAG", model.KindBenchmark, 1, []string{"RAG", "чанкинг"}},
}

// Generated papers take their v2 fields from these pools by index.
var (
	topicPool  = []string{"дистилляция ретриверов", "сжатие KV-кэша", "роутинг экспертов", "иерархические индексы", "переранжирование кросс-энкодером", "контрастивное дообучение", "многоязычный поиск", "самопроверка LLM", "обучение по учебному плану"}
	prereqPool = []string{"трансформеры", "dense retrieval", "BM25", "LoRA", "KV-кэш", "attention", "nDCG", "дистилляция", "mixture-of-experts"}
)

func generatedAbout(i int, c *content) about {
	if i%7 == 5 {
		return about{} // a summary made before v2
	}
	a := about{
		topic: c.topics[i%len(c.topics)],
		kind:  model.Kinds[i%len(model.Kinds)],
		level: 1 + (i*3)%5,
	}
	for k := 0; k < 2+i%3; k++ {
		a.prereq = append(a.prereq, c.prereqs[(i+k*4)%len(c.prereqs)])
	}
	return a
}

var (
	wordsA  = []string{"Efficient", "Robust", "Scalable", "Sparse", "Adaptive", "Contrastive", "Hierarchical", "Late", "Causal", "Federated", "Multilingual", "Structured"}
	wordsB  = []string{"Retrieval", "Chunking", "Attention", "Routing", "Distillation", "Tokenization", "Alignment", "Decoding", "Embeddings", "Reranking", "Pretraining", "Evaluation"}
	wordsC  = []string{"for Long Documents", "in Mixture-of-Experts", "with Small Models", "at Scale", "for Scientific QA", "without Retraining", "under Distribution Shift", "for Multilingual Search", "via Self-Supervision", "in Practice"}
	cats    = []string{"cs.CL", "cs.IR", "cs.LG", "stat.ML", "cs.AI", "cs.CL", "cs.IR", "physics.comp-ph"}
	tagPool = []string{"rag", "chunking", "beir", "eval", "long-context", "agents", "moe", "retrieval-augmented-generation", "long-ctx", "tokenization", "theory", "paper", "benchmark"}
	authors = []string{"Ivan Petrov", "Maria Chen", "Lukas Weber", "Anna Ivanova", "Kenji Sato", "Priya Natarajan", "Tom Müller", "Olga Smirnova", "Jae-won Park", "Sofia Rossi", "Ahmed Hassan", "Elena Popova"}
)

// Options configure the generated library.
type Options struct {
	// N is the number of papers; 0 means the hand-written demo set plus
	// generated papers up to 50.
	N    int
	Days int // papers are spread over this many days (default 5)
	Now  time.Time
	Seed uint64
	// NoFavoritesFeed omits the "Favorites" pseudo feed from ListFeeds.
	NoFavoritesFeed bool
	// NoLaterFeed omits the "Later" (read later) pseudo feed from ListFeeds.
	NoLaterFeed bool
	// Feeds are the configured feeds (default: rag, ml, moe (tag), nlp-ru).
	Feeds []FeedDef
	// Lang is the language of the summaries and messages of the fakes
	// (default English).
	Lang i18n.Lang
}

// FeedDef is a configured feed of the fake store.
type FeedDef struct {
	Name, Def, Tag string
	LastErr        string
	LastFetch      time.Time
}

func defaultFeeds(now time.Time, c *content) []FeedDef {
	t := now.Add(-37 * time.Minute)
	return []FeedDef{
		{Name: "rag", Def: `cs.CL cs.IR + abs:"retrieval augmented" OR abs:RAG`, LastFetch: t},
		{Name: "ml", Def: "cs.LG stat.ML", LastFetch: t},
		{Name: "moe", Def: fmt.Sprintf(c.tagDef, "mixture-of-experts"), Tag: "moe", LastFetch: t},
		{Name: "nlp-ru", Def: "cs.CL + abs:russian", LastErr: "503", LastFetch: now.Add(-4 * 24 * time.Hour)},
	}
}

// generate builds the papers of the library.
func generate(o Options) []*paper {
	rng := rand.New(rand.NewPCG(o.Seed, 42))
	c := contentFor(o.Lang)
	n := o.N
	demo := n == 0
	if demo {
		n = 50
	}
	days := o.Days
	if days <= 0 {
		days = 5
	}
	perDay := max(1, (n+days-1)/days)
	out := make([]*paper, 0, n)
	downloading := false
	day0 := time.Date(o.Now.Year(), o.Now.Month(), o.Now.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		d := i / perDay
		pub := day0.AddDate(0, 0, -d).Add(time.Duration(23-i%perDay%23) * time.Hour)
		id := fmt.Sprintf("2612.%05d", 11873-i*37)
		if o.N > 0 {
			id = fmt.Sprintf("2612.%05d", 99999-i)
		}
		p := &paper{status: model.StatusSeen, version: 1 + i%3}
		p.id = id
		p.published = pub
		var s sample
		if demo && i < len(samples) {
			s = samples[i]
			if c.oneLiners != nil {
				s.oneLiner = c.oneLiners[i]
			}
		} else {
			title := wordsA[rng.IntN(len(wordsA))] + " " + wordsB[rng.IntN(len(wordsB))] + " " + wordsC[rng.IntN(len(wordsC))]
			if i%7 == 3 {
				title = "Chunk-Level " + title
			}
			s = sample{title: title, oneLiner: oneLinerFor(rng, c), cat: cats[rng.IntN(len(cats))]}
			for k := 0; k < rng.IntN(4); k++ {
				s.tags = appendUniq(s.tags, tagPool[rng.IntN(len(tagPool))])
			}
			s.feeds = []string{"rag"}
			if strings.HasPrefix(s.cat, "cs.LG") || s.cat == "stat.ML" {
				s.feeds = []string{"ml"}
			}
		}
		p.title, p.cat, p.feeds = s.title, s.cat, s.feeds
		p.cats = []string{s.cat}
		if s.cat == "cs.CL" {
			p.cats = append(p.cats, "cs.IR", "cs.LG")
		}
		p.suggested = s.tags
		na := 2 + rng.IntN(14)
		for k := 0; k < na; k++ {
			p.authors = append(p.authors, authors[(i+k*5)%len(authors)])
		}
		if demo && i < len(c.about) {
			p.about = c.about[i]
		} else {
			p.about = generatedAbout(i, c)
		}
		p.abstract = abstractFor(s.title, s.oneLiner)
		p.oneLiner = s.oneLiner
		// Status: the freshest day is mostly new.
		switch {
		case d == 0 && i%6 != 4:
			p.status = model.StatusNew
		case d == 1 && i%3 == 0:
			p.status = model.StatusNew
		case i%11 == 4:
			p.status = model.StatusLater
		}
		p.favorite = i%9 == 0 || i == 4
		// Pipeline state.
		p.analysis = model.JobDone
		p.pdf = model.FileReady
		p.text = model.FileReady
		switch {
		case i%13 == 2 && !downloading:
			p.pdf, p.text, p.analysis = model.FileDownloading, model.FileNone, model.JobPending
			p.doneBytes = 1_200_000
			downloading = true
		case i%13 == 2:
			p.pdf, p.text, p.analysis = model.FileNone, model.FileNone, model.JobPending
		case i%13 == 3:
			p.analysis = model.JobPending // PDF ready, waiting for the LLM
		case i%17 == 6:
			p.pdf, p.text = model.FileError, model.FileNone
			p.pdfErr = "HTTP 404 Not Found"
		case i%19 == 7:
			p.analysis = model.JobFailed
			p.analysisErr = "ollama: context deadline exceeded"
		case i%23 == 8:
			p.pdf, p.text = model.FileNone, model.FileNone
		}
		p.planned = s.oneLiner
		if p.planned == "" {
			p.planned = oneLinerFor(rng, c)
		}
		if p.analysis != model.JobDone {
			p.oneLiner = ""
		}
		p.sizeBytes = int64(800_000 + rng.IntN(4_000_000))
		p.pages = 8 + rng.IntN(30)
		out = append(out, p)
	}
	return out
}

func appendUniq(ss []string, s string) []string {
	for _, x := range ss {
		if x == s {
			return ss
		}
	}
	return append(ss, s)
}

// One-liners of generated papers are composed from three pools, so the
// demo does not repeat the same handful of sentences.
var (
	olSubjects = []string{"метод", "простая эвристика", "новая функция потерь", "дистилляция в малую модель",
		"переранжирование кросс-энкодером", "LoRA-адаптер", "предобучение на синтетике", "сжатие KV-кэша",
		"роутинг экспертов", "иерархический индекс", "контрастивное дообучение", "самопроверка модели",
		"гибридный BM25+dense поиск", "обучение по учебному плану"}
	olEffects = []string{"даёт +%d nDCG на BEIR", "ускоряет инференс в %d раза", "снижает память на %d0%%",
		"поднимает EM на %d пунктов", "сокращает галлюцинации на %d0%%", "догоняет модель в %d раза больше",
		"экономит %d0%% токенов контекста", "улучшает Recall@10 на %d пунктов", "снижает задержку до %d0 мс"}
	olQualifiers = []string{"без дообучения", "на длинных документах", "для 7B-моделей", "на русском и английском",
		"при том же бюджете", "на 5 из 6 бенчмарков", "без потери качества", "на одном GPU", "", ""}
	abstractLeads = []string{"We study %s.", "This paper revisits %s.", "We present a systematic analysis of %s.",
		"We introduce a new approach to %s.", "Can %s be made practical?", "We propose a benchmark for %s."}
)

func oneLinerFor(rng *rand.Rand, c *content) string {
	s := c.olSubjects[rng.IntN(len(c.olSubjects))] + " " +
		fmt.Sprintf(c.olEffects[rng.IntN(len(c.olEffects))], 2+rng.IntN(7))
	if q := c.olQuals[rng.IntN(len(c.olQuals))]; q != "" {
		s += " " + q
	}
	return s
}

func abstractFor(title, ol string) string {
	lead := fmt.Sprintf(abstractLeads[len(title)%len(abstractLeads)], strings.ToLower(title))
	return lead + " Existing approaches either ignore the structure of the problem or require expensive retraining. " +
		"We propose a simple method and evaluate it on a wide range of benchmarks; " + ol + ". " +
		"Our analysis shows where the gains come from and when the method fails. Code and data are released."
}

func summaryFor(p *paper, now time.Time, c *content) *model.Summary {
	src := model.SourcePDF
	if p.pdf == model.FileError {
		src = model.SourceAbstract
	}
	return &model.Summary{
		OneLiner:      p.oneLiner,
		Topic:         p.about.topic,
		Kind:          p.about.kind,
		Level:         p.about.level,
		Prerequisites: p.about.prereq,
		Problem:       c.problem,
		Approach:      c.approach,
		Results:       c.results,
		ReadIf:        c.readIf,
		Tags:          p.suggested,
		PaperID:       p.id,
		Source:        src,
		Model:         "tarxiv-summarizer",
		CreatedAt:     p.published.Add(2 * time.Hour),
	}
}

func textFor(p *paper) string {
	var b strings.Builder
	for pg := 1; pg <= min(p.pages, 6); pg++ {
		if pg > 1 {
			b.WriteString("\f")
		}
		fmt.Fprintf(&b, "%d Section %d\n\n", pg, pg)
		for k := 0; k < 3; k++ {
			b.WriteString("Retrieval-augmented generation combines a retriever with a generator.\nThe retriever selects passages that are then\nconcatenated with the question. ")
			b.WriteString("We chunk documents after encoding them with a long-context model, which preserves\ncontext across chunk boundaries.\n\n")
		}
	}
	return b.String()
}

// row converts a paper to a list row.
func (s *Store) row(p *paper) tui.PaperRow {
	r := tui.PaperRow{
		ID: p.id, Version: p.version, Published: p.published,
		Status: p.status, Favorite: p.favorite, InLibrary: true,
		Analysis: p.analysis, PrimaryCat: p.cat, Title: p.title, OneLiner: p.oneLiner,
		AbstractLead: firstSentence(p.abstract),
	}
	if p.oneLiner != "" { // the summary exists
		r.Topic, r.Kind, r.Level = p.about.topic, p.about.kind, p.about.level
	}
	switch p.pdf {
	case model.FileReady:
		r.Cache = tui.CacheOK
		if p.text != model.FileReady {
			r.Cache = tui.CacheBusy
		}
	case model.FileDownloading:
		r.Cache = tui.CacheBusy
	case model.FileError:
		r.Cache = tui.CacheFailed
	}
	if p.analysis == model.JobDone || p.analysis == model.JobFailed || p.analysis == model.JobRunning {
		r.Tags = s.acceptedOf(p)
	}
	return r
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// contentRU is the Russian content: the original demo data (the Russian
// goldens are made from it).
var contentRU = content{
	about:      sampleAbout,
	topics:     topicPool,
	prereqs:    prereqPool,
	olSubjects: olSubjects,
	olEffects:  olEffects,
	olQuals:    olQualifiers,
	problem:    "при обычном подходе теряется контекст документа; качество на длинных текстах проседает",
	approach:   "авторы кодируют документ целиком и переносят агрегацию на последний шаг, не меняя индекс",
	readIf:     "строите RAG по длинным документам",
	results:    []string{"+4.1 nDCG@10 на BEIR (среднее по 13 задачам)", "без изменения индекса и дообучения", "в 1.3 раза медленнее индексирование"},
	planned:    "добавлено из поиска arXiv; сводка сгенерирована симулятором",
	simulated:  "сводка сгенерирована симулятором",
	noNew:      "arXiv: лент обновлено, новых статей нет",
	answer: [3]string{
		"По вашей библиотеке это, скорее всего, %s [1]: документ кодируется целиком, а чанки пулятся после энкодера. ",
		"Сравнение энкодеров для длинных документов — в [2]; ",
		"ускорение самого attention на длинном контексте — в [3] и [5].\n\nЕсли нужно одно чтение — начните с [1].",
	},
	tagDef:     "#%s (тег)",
	feedExists: "лента «%s» уже есть",
	noFeed:     "нет ленты %q",
	rej:        "тег %q отклонён",
}
